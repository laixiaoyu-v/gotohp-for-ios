package core

import (
	"bytes"
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

type PhotoLibraryEntry struct {
	ID       string
	Revision [sha256.Size]byte // zero if Photos has no reliable version metadata
	UploadAsset
}

type PhotoLibraryScan struct {
	Entries     []PhotoLibraryEntry
	Limited     bool
	Unavailable int
}

type StartPhotoSyncEvent struct {
	Account string `json:"account"`
	Full    bool   `json:"full"`
}

type PhotoSyncProgress struct {
	Phase       string `json:"phase"`
	Account     string `json:"account"`
	Limited     bool   `json:"limited"`
	Total       int    `json:"total"`
	Processed   int    `json:"processed"`
	Remembered  int    `json:"remembered"`
	Existing    int    `json:"existing"`
	Uploaded    int    `json:"uploaded"`
	Pending     int    `json:"pending"`
	PartialLive int    `json:"partialLive"`
	Unavailable int    `json:"unavailable"`
	Problem     string `json:"problem"`
}

type photoSyncParts uint8

const (
	syncOriginal photoSyncParts = 1 << iota
	syncVideo
	syncLinked
)

// SyncPhotoLibrary reserves the uploader before asking for photo permissions.
// Each completed result is persisted as the run proceeds, including on cancel.
func (m *UploadManager) SyncPhotoLibrary(opts UploadOptions, full bool, scan func(context.Context) (PhotoLibraryScan, error), report func(PhotoSyncProgress)) error {
	opts = opts.normalized()
	opts.Api.Account = strings.TrimSpace(opts.Api.Account)
	if opts.Api.Account == "" {
		return errors.New("请选择要同步到的 Google 账号。")
	}
	api, err := NewApi(opts.Api)
	if err != nil {
		return fmt.Errorf("无法使用所选 Google 账号：%w", err)
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		return fmt.Errorf("无法打开同步索引目录：%w", err)
	}
	if !m.startRun(opts) {
		return errors.New("已有上传或同步正在进行。")
	}
	stop := m.getCancelChan()
	go func() {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		go func() {
			select {
			case <-stop:
				cancel()
			case <-ctx.Done():
			}
		}()
		defer api.client.CloseIdleConnections()

		progress := PhotoSyncProgress{Phase: "scanning", Account: opts.Api.Account}
		report(progress)
		err := runPhotoSync(ctx, api, filepath.Join(dir, "gotohp", "photo-sync.sqlite3"), opts, full, scan, &progress, report)
		progress.Phase = "finished"
		if ctx.Err() != nil {
			progress.Phase = "cancelled"
		} else if err != nil {
			progress.Phase = "failed"
			progress.Problem = err.Error()
		}
		m.endRun()
		report(progress)
	}()
	return nil
}

func runPhotoSync(ctx context.Context, api *Api, indexPath string, opts UploadOptions, full bool, scan func(context.Context) (PhotoLibraryScan, error), progress *PhotoSyncProgress, report func(PhotoSyncProgress)) error {
	library, err := scan(ctx)
	if err != nil {
		return err
	}
	progress.Limited = library.Limited
	progress.Total = len(library.Entries) + library.Unavailable
	progress.Processed = library.Unavailable
	progress.Unavailable = library.Unavailable
	if len(library.Entries) == 0 && !full {
		return nil
	}

	index, err := openPhotoSyncIndex(ctx, indexPath, opts.Api.Account)
	if err != nil {
		return fmt.Errorf("无法打开相册同步索引：%w", err)
	}
	defer index.close()
	if full {
		// A cancelled full check leaves unchecked items pending for the next run.
		if err := index.resetConfirmations(ctx); err != nil {
			return fmt.Errorf("无法开始完整复查：%w", err)
		}
	}
	if len(library.Entries) > 0 {
		progress.Phase = "syncing"
		report(*progress)
		syncPhotoEntries(ctx, api, index, library.Entries, opts, progress, report)
	}
	return nil
}

type photoSyncResult uint8

const (
	photoSyncRemembered photoSyncResult = iota
	photoSyncExisting
	photoSyncUploaded
	photoSyncUnavailable
	photoSyncPartialLive
)

type photoSyncOutcome struct {
	result  photoSyncResult
	problem string
}

func syncPhotoEntries(ctx context.Context, api *Api, index *photoSyncIndex, entries []PhotoLibraryEntry, opts UploadOptions, progress *PhotoSyncProgress, report func(PhotoSyncProgress)) {
	threads := min(opts.Threads, len(entries), 8)
	jobs := make(chan PhotoLibraryEntry)
	outcomes := make(chan photoSyncOutcome, threads)
	var workers sync.WaitGroup
	var matches photoSyncMatches
	for range threads {
		// The transport is safe to share; token and request state are per worker.
		client := *api
		client.authResponseCache = maps.Clone(api.authResponseCache)
		workers.Go(func() {
			for entry := range jobs {
				result, err := syncPhotoEntry(ctx, &client, index, &matches, entry, opts)
				if err != nil && ctx.Err() != nil {
					return
				}
				outcome := photoSyncOutcome{result: result}
				if err != nil {
					outcome.problem = fmt.Sprintf("%s：%v", filepath.Base(entry.Original.Path), err)
				}
				outcomes <- outcome
			}
		})
	}
	go func() {
		defer close(jobs)
		for _, entry := range entries {
			select {
			case <-ctx.Done():
				return
			case jobs <- entry:
			}
		}
	}()
	go func() {
		workers.Wait()
		close(outcomes)
	}()

	lastReport := time.Now()
	for outcome := range outcomes {
		progress.Processed++
		switch {
		case outcome.problem != "":
			progress.Pending++
			progress.Problem = outcome.problem
		case outcome.result == photoSyncRemembered:
			progress.Remembered++
		case outcome.result == photoSyncExisting:
			progress.Existing++
		case outcome.result == photoSyncUploaded:
			progress.Uploaded++
		case outcome.result == photoSyncPartialLive:
			progress.PartialLive++
		case outcome.result == photoSyncUnavailable:
			progress.Unavailable++
		}
		if time.Since(lastReport) >= 200*time.Millisecond {
			report(*progress)
			lastReport = time.Now()
		}
	}
}

func photoSyncPlan(entry PhotoLibraryEntry, opts UploadOptions) photoSyncParts {
	supported := func(source UploadSource) bool {
		return source.Open != nil && (opts.DisableUnsupportedFilesFilter || isSupportedByGooglePhotos(source.Path))
	}
	var parts photoSyncParts
	if supported(entry.Original) {
		parts |= syncOriginal
	}
	if entry.PairedVideo == nil {
		return parts
	}
	if supported(*entry.PairedVideo) {
		parts |= syncVideo
	}
	if opts.PairLivePhotos {
		if parts == syncOriginal|syncVideo {
			return parts | syncLinked
		}
		return 0
	}
	return parts
}

func syncPhotoEntry(ctx context.Context, api *Api, index *photoSyncIndex, matches *photoSyncMatches, entry PhotoLibraryEntry, opts UploadOptions) (photoSyncResult, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	parts := photoSyncPlan(entry, opts)
	if parts == 0 {
		return photoSyncUnavailable, nil
	}
	cacheable := entry.Revision != [sha256.Size]byte{}
	var record photoSyncRecord
	if cacheable {
		var err error
		record, err = index.record(ctx, entry.ID)
		if err != nil {
			return 0, fmt.Errorf("读取同步索引失败：%w", err)
		}
		if !bytes.Equal(record.revision, entry.Revision[:]) {
			record = photoSyncRecord{}
		}
		if record.confirmed&parts == parts {
			return photoSyncRemembered, nil
		}
	}

	prepared := make([]preparedUploadSource, 0, 2)
	needsCheck := parts &^ record.confirmed
	if parts&syncLinked != 0 {
		// A linked upload always uses both originals, even if they were checked separately.
		needsCheck = parts
	}
	var checkedParts []photoSyncParts
	var save bool
	for _, part := range []photoSyncParts{syncOriginal, syncVideo} {
		if needsCheck&part == 0 {
			continue
		}
		source, fingerprint := entry.Original, &record.original
		dateFromFilename := opts.SetDateFromFilename
		if part == syncVideo {
			source, fingerprint = *entry.PairedVideo, &record.video
			dateFromFilename = dateFromFilename && parts&syncLinked == 0
		}
		item, calculated, err := fingerprint.prepare(ctx, source, dateFromFilename)
		if err != nil {
			return 0, fmt.Errorf("读取相册原件失败：%w", err)
		}
		save = save || calculated
		prepared = append(prepared, item)
		checkedParts = append(checkedParts, part)
	}
	if cacheable && save {
		if err := index.saveFingerprints(ctx, entry, &record); err != nil {
			return 0, fmt.Errorf("保存文件指纹失败：%w", err)
		}
	}

	confirmed := record.confirmed
	result := photoSyncExisting
	var uploadErr error
	if parts&syncLinked != 0 {
		result, uploadErr = matches.syncLivePhoto(ctx, api, prepared[0], prepared[1], opts.UpdateExistingPhotosToLive)
		if uploadErr == nil && result != photoSyncPartialLive {
			confirmed |= parts
		}
	} else {
		for i, source := range prepared {
			var uploaded bool
			uploaded, uploadErr = matches.syncOriginal(ctx, api, source)
			if uploadErr != nil {
				break
			}
			confirmed |= checkedParts[i]
			if uploaded {
				result = photoSyncUploaded
			}
		}
	}
	changed := errors.Is(uploadErr, errOriginalResourceChanged)
	if !cacheable || (!changed && confirmed == record.confirmed) {
		return result, uploadErr
	}
	// Preserve completed work even if the user stopped the run during another
	// component, or immediately after Google accepted this one.
	writeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if changed {
		// A stale fingerprint must never cause the next attempt to skip the read.
		return 0, errors.Join(uploadErr, index.invalidate(writeCtx, record))
	}
	if err := index.confirm(writeCtx, record, confirmed); err != nil {
		return 0, errors.Join(uploadErr, fmt.Errorf("保存同步结果失败：%w", err))
	}
	return result, uploadErr
}

func (fp *photoFingerprint) prepare(ctx context.Context, source UploadSource, dateFromFilename bool) (preparedUploadSource, bool, error) {
	if len(fp.sha1) == sha1.Size {
		timestamp, err := source.uploadTimestamp(dateFromFilename)
		return preparedUploadSource{UploadSource: source, sha1: fp.sha1, size: fp.size, timestamp: timestamp}, false, err
	}
	prepared, err := source.prepare(ctx, dateFromFilename)
	if err == nil {
		*fp = photoFingerprint{sha1: prepared.sha1, size: prepared.size}
	}
	return prepared, true, err
}

// Serialize simultaneous checks/uploads of the same bytes within one run.
// Once confirmed by Google, the hash also covers other local copies in the batch.
type photoSyncMatchBucket struct {
	sync.Mutex
	present map[string]bool
}

type photoSyncMatches [64]photoSyncMatchBucket

func (matches *photoSyncMatches) bucket(source preparedUploadSource) int {
	return int(source.sha1[0]) % len(matches)
}

func (b *photoSyncMatchBucket) check(ctx context.Context, api *Api, sum []byte) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if b.present[string(sum)] {
		return true, nil
	}
	checkCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	key, err := api.findRemoteMediaByHash(checkCtx, sum)
	if err != nil {
		return false, fmt.Errorf("云端查重失败：%w", err)
	}
	if key != "" {
		b.confirm(sum)
	}
	return key != "", nil
}

func (b *photoSyncMatchBucket) confirm(sum []byte) {
	if b.present == nil {
		b.present = make(map[string]bool)
	}
	b.present[string(sum)] = true
}

func (matches *photoSyncMatches) syncOriginal(ctx context.Context, api *Api, source preparedUploadSource) (bool, error) {
	bucket := &matches[matches.bucket(source)]
	bucket.Lock()
	defer bucket.Unlock()
	if found, err := bucket.check(ctx, api, source.sha1); found || err != nil {
		return false, err
	}
	if _, err := uploadPreparedSource(ctx, api, source, 0, NopReporter{}); err != nil {
		return false, fmt.Errorf("补传失败：%w", err)
	}
	bucket.confirm(source.sha1)
	return true, nil
}

func (matches *photoSyncMatches) syncLivePhoto(ctx context.Context, api *Api, photo, video preparedUploadSource, updateExisting bool) (photoSyncResult, error) {
	photoIndex, videoIndex := matches.bucket(photo), matches.bucket(video)
	first, second := min(photoIndex, videoIndex), max(photoIndex, videoIndex)
	matches[first].Lock()
	defer matches[first].Unlock()
	if first != second {
		matches[second].Lock()
		defer matches[second].Unlock()
	}

	photoBucket, videoBucket := &matches[photoIndex], &matches[videoIndex]
	photoExists, err := photoBucket.check(ctx, api, photo.sha1)
	if err != nil {
		return 0, err
	}
	videoExists, err := videoBucket.check(ctx, api, video.sha1)
	if err != nil {
		return 0, err
	}
	if photoExists && videoExists {
		// Hash matching confirms the originals are present; it doesn't show
		// whether Google Photos displays them as one item or two.
		return photoSyncExisting, nil
	}
	if videoExists || (photoExists && !updateExisting) {
		return photoSyncPartialLive, nil
	}
	policy := buildLivePhotoCommitPolicy(api)
	if photoExists {
		if _, err := reconcileExistingLivePhoto(ctx, api, photo, video, policy, 0, NopReporter{}); err != nil {
			return 0, fmt.Errorf("升级实况照片失败：%w", err)
		}
	} else if _, err := uploadPreparedLivePhoto(ctx, api, photo, video, policy, 0, NopReporter{}); err != nil {
		return 0, fmt.Errorf("补传实况照片失败：%w", err)
	}
	photoBucket.confirm(photo.sha1)
	videoBucket.confirm(video.sha1)
	return photoSyncUploaded, nil
}
