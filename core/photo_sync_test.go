package core

import (
	"bytes"
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"app/generated"

	"google.golang.org/protobuf/proto"
)

func TestPhotoSyncReusesFingerprintsAcrossAccountsAndFullChecks(t *testing.T) {
	var opens atomic.Int32
	entry := testPhotoEntry("photo-1", &opens)
	indexPath := filepath.Join(t.TempDir(), "photo-sync.sqlite3")
	remoteMatch := testPhotoMatch(t)
	var checks atomic.Int32
	status := http.StatusOK
	api := streamUploadTestAPI(func(req *http.Request) *http.Response {
		checks.Add(1)
		if req.URL.Host != "photosdata-pa.googleapis.com" || req.URL.String() == photosCreateMediaItemsEndpoint {
			t.Errorf("unexpected upload during deduplication: %s %s", req.Method, req.URL)
		}
		return &http.Response{StatusCode: status, Body: io.NopCloser(bytes.NewReader(remoteMatch))}
	})

	run := func(account string, full bool) PhotoSyncProgress {
		return testRunPhotoSync(t, api, indexPath, UploadOptions{
			Api: ApiOptions{Account: account}, Threads: 1, ForceUpload: true,
		}, full, entry)
	}
	if first := run("first@example.com", false); first.Existing != 1 || opens.Load() != 1 || checks.Load() != 1 {
		t.Fatalf("initial run: %+v, opens=%d, checks=%d", first, opens.Load(), checks.Load())
	}
	if next := run("FIRST@example.com", false); next.Remembered != 1 || opens.Load() != 1 || checks.Load() != 1 {
		t.Fatalf("second run: %+v, opens=%d, checks=%d", next, opens.Load(), checks.Load())
	}
	if other := run("second@example.com", false); other.Existing != 1 || opens.Load() != 1 || checks.Load() != 2 {
		t.Fatalf("different account: %+v, opens=%d, checks=%d", other, opens.Load(), checks.Load())
	}

	status = http.StatusServiceUnavailable
	if full := run("first@example.com", true); full.Pending != 1 || opens.Load() != 1 || checks.Load() != 3 {
		t.Fatalf("failed full check: %+v, opens=%d, checks=%d", full, opens.Load(), checks.Load())
	}
	status = http.StatusOK
	if other := run("second@example.com", false); other.Remembered != 1 || checks.Load() != 3 {
		t.Fatalf("full check cleared another account: %+v, checks=%d", other, checks.Load())
	}
	if retry := run("first@example.com", false); retry.Existing != 1 || opens.Load() != 1 || checks.Load() != 4 {
		t.Fatalf("retry after full check: %+v, opens=%d, checks=%d", retry, opens.Load(), checks.Load())
	}

	entry.Revision = sha256.Sum256([]byte("changed metadata"))
	if changed := run("first@example.com", false); changed.Existing != 1 || opens.Load() != 2 || checks.Load() != 5 {
		t.Fatalf("changed asset: %+v, opens=%d, checks=%d", changed, opens.Load(), checks.Load())
	}
	if other := run("second@example.com", false); other.Existing != 1 || opens.Load() != 2 || checks.Load() != 6 {
		t.Fatalf("changed asset for other account: %+v, opens=%d, checks=%d", other, opens.Load(), checks.Load())
	}

	testRunPhotoSync(t, api, indexPath, UploadOptions{Api: ApiOptions{Account: "first@example.com"}}, true)
	if other := run("second@example.com", false); other.Remembered != 1 || checks.Load() != 6 {
		t.Fatalf("empty full check cleared another account: %+v, checks=%d", other, checks.Load())
	}
	if retry := run("first@example.com", false); retry.Existing != 1 || opens.Load() != 2 || checks.Load() != 7 {
		t.Fatalf("retry after empty full check: %+v, opens=%d, checks=%d", retry, opens.Load(), checks.Load())
	}
}

func TestPhotoSyncUploadsIdenticalMissingMediaOnce(t *testing.T) {
	var opens, checks, puts, commits atomic.Int32
	first := testPhotoEntry("copy-1", &opens)
	second := testPhotoEntry("copy-2", &opens)
	indexPath := filepath.Join(t.TempDir(), "photo-sync.sqlite3")
	commitResponse := testPhotoCommit(t)
	api := streamUploadTestAPI(func(req *http.Request) *http.Response {
		resp := &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: http.NoBody}
		switch {
		case req.URL.String() == photosCreateMediaItemsEndpoint:
			commits.Add(1)
			resp.Body = io.NopCloser(bytes.NewReader(commitResponse))
		case req.Method == http.MethodPut:
			puts.Add(1)
			data, err := io.ReadAll(req.Body)
			if err != nil || string(data) != "identical original" {
				t.Errorf("PUT original: %q, error=%v", data, err)
			}
			resp.Body = io.NopCloser(strings.NewReader("\x08\x02\x12\x01p"))
		case req.URL.Host == "photos.googleapis.com":
			resp.Header.Set("X-GUploader-UploadID", "test")
		default:
			checks.Add(1) // Still absent until the account's commit becomes visible.
		}
		return resp
	})
	opts := UploadOptions{Api: ApiOptions{Account: "first@example.com"}, Threads: 2, DeleteFromHost: true}
	progress := testRunPhotoSync(t, api, indexPath, opts, false, first, second)
	if progress.Uploaded != 1 || progress.Existing != 1 || checks.Load() != 1 || puts.Load() != 1 || commits.Load() != 1 {
		t.Fatalf("sync results: %+v, checks=%d, puts=%d, commits=%d", progress, checks.Load(), puts.Load(), commits.Load())
	}
	if next := testRunPhotoSync(t, api, indexPath, opts, false, first, second); next.Remembered != 2 || opens.Load() != 3 {
		t.Fatalf("next sync: %+v, opens=%d", next, opens.Load())
	}
	if full := testRunPhotoSync(t, api, indexPath, opts, true, first, second); full.Uploaded != 1 || full.Existing != 1 || checks.Load() != 2 || opens.Load() != 4 {
		t.Fatalf("full recheck should restore missing bytes without rehashing: %+v, opens=%d, checks=%d", full, opens.Load(), checks.Load())
	}
}

func TestPhotoSyncKeepsCompletedResultsOnCancel(t *testing.T) {
	var opens, checks atomic.Int32
	first := testPhotoEntry("confirmed", &opens)
	second := testPhotoEntry("cancelled", &opens)
	second.Original.Open = func(context.Context) (io.ReadCloser, error) {
		opens.Add(1)
		return io.NopCloser(strings.NewReader("different original")), nil
	}
	second.PairedVideo = &UploadSource{Path: "相册/2/paired.MOV", Open: func(context.Context) (io.ReadCloser, error) {
		opens.Add(1)
		return io.NopCloser(strings.NewReader("paired video")), nil
	}}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	remoteMatch := testPhotoMatch(t)
	api := streamUploadTestAPI(func(req *http.Request) *http.Response {
		if checks.Add(1) == 3 {
			cancel()
			if req.Context().Err() == nil {
				t.Error("cloud check did not receive the cancelled context")
			}
			return &http.Response{StatusCode: http.StatusServiceUnavailable, Body: http.NoBody}
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(bytes.NewReader(remoteMatch))}
	})
	path := filepath.Join(t.TempDir(), "photo-sync.sqlite3")
	opts := UploadOptions{Api: ApiOptions{Account: "first@example.com"}, Threads: 1}
	var stopped PhotoSyncProgress
	err := runPhotoSync(ctx, api, path, opts, false, func(context.Context) (PhotoLibraryScan, error) {
		return PhotoLibraryScan{Entries: []PhotoLibraryEntry{first, second}}, nil
	}, &stopped, func(PhotoSyncProgress) {})
	if err != nil || stopped.Existing != 1 || stopped.Processed != 1 {
		t.Fatalf("cancelled run: %+v, error=%v", stopped, err)
	}
	if next := testRunPhotoSync(t, api, path, opts, false, first, second); next.Remembered != 1 || next.Existing != 1 || opens.Load() != 3 || checks.Load() != 4 {
		t.Fatalf("resumed run: %+v, opens=%d, checks=%d", next, opens.Load(), checks.Load())
	}
}

func TestPhotoSyncOnlyUpgradesIncompleteLivePhotoWhenEnabled(t *testing.T) {
	var opens, checks, puts, commits atomic.Int32
	const videoBytes = "paired video"
	entry := testPhotoEntry("live-1", &opens)
	entry.PairedVideo = &UploadSource{Path: "相册/1/photo.MOV", Open: func(context.Context) (io.ReadCloser, error) {
		opens.Add(1)
		return io.NopCloser(strings.NewReader(videoBytes)), nil
	}}
	still := sha1.Sum([]byte("identical original"))
	video := sha1.Sum([]byte(videoBytes))
	remoteMatch := testPhotoMatch(t)
	commitResponse := testPhotoCommit(t)
	api := streamUploadTestAPI(func(req *http.Request) *http.Response {
		data, err := io.ReadAll(req.Body)
		if err != nil {
			t.Errorf("read request: %v", err)
		}
		resp := &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: http.NoBody}
		switch {
		case req.URL.String() == photosCreateMediaItemsEndpoint:
			commits.Add(1)
			var request generated.CreateMediaItemsRequest
			if err := proto.Unmarshal(data, &request); err != nil || len(request.GetBlueprintArray()) != 1 {
				t.Errorf("invalid Live Photo reconciliation: %v", err)
				return resp
			}
			item := request.GetBlueprintArray()[0]
			if !bytes.Equal(item.GetSourceSha1(), video[:]) || !bytes.Equal(item.GetReconcileInfo().GetSourceSha1(), still[:]) ||
				item.GetReconcileInfo().GetReconcileType() != generated.ReconcileType_RECONCILE_TYPE_PHODEO {
				t.Errorf("unexpected reconciliation item: %v", item)
			}
			resp.Body = io.NopCloser(bytes.NewReader(commitResponse))
		case req.Method == http.MethodPut:
			puts.Add(1)
			if string(data) != videoBytes {
				t.Errorf("upload should send only the missing video; got %q", data)
			}
			resp.Body = io.NopCloser(strings.NewReader("\x08\x02\x12\x01v"))
		case req.URL.Host == "photos.googleapis.com":
			resp.Header.Set("X-GUploader-UploadID", "test")
		default:
			checks.Add(1)
			var hashReq generated.HashCheck
			if err := proto.Unmarshal(data, &hashReq); err != nil || req.URL.Host != "photosdata-pa.googleapis.com" {
				t.Errorf("unexpected lookup: %s %s, error=%v", req.Method, req.URL, err)
			}
			if bytes.Equal(hashReq.GetField1().GetField1().GetSha1Hash(), still[:]) {
				resp.Body = io.NopCloser(bytes.NewReader(remoteMatch))
			}
		}
		return resp
	})
	path := filepath.Join(t.TempDir(), "photo-sync.sqlite3")
	opts := UploadOptions{Api: ApiOptions{Account: "first@example.com"}, Threads: 1, PairLivePhotos: true}
	if first := testRunPhotoSync(t, api, path, opts, false, entry); first.PartialLive != 1 || checks.Load() != 2 {
		t.Fatalf("partial Live Photo: %+v, checks=%d", first, checks.Load())
	}
	if next := testRunPhotoSync(t, api, path, opts, false, entry); next.PartialLive != 1 || opens.Load() != 2 || checks.Load() != 4 {
		t.Fatalf("partial Live Photo retry: %+v, opens=%d, checks=%d", next, opens.Load(), checks.Load())
	}
	opts.UpdateExistingPhotosToLive = true
	if upgraded := testRunPhotoSync(t, api, path, opts, false, entry); upgraded.Uploaded != 1 || opens.Load() != 3 || puts.Load() != 1 || commits.Load() != 1 {
		t.Fatalf("Live Photo repair: %+v, opens=%d, puts=%d, commits=%d", upgraded, opens.Load(), puts.Load(), commits.Load())
	}
	if next := testRunPhotoSync(t, api, path, opts, false, entry); next.Remembered != 1 || checks.Load() != 6 {
		t.Fatalf("upgraded Live Photo: %+v, checks=%d", next, checks.Load())
	}
}

func testPhotoEntry(id string, opens *atomic.Int32) PhotoLibraryEntry {
	return PhotoLibraryEntry{
		ID: id, Revision: sha256.Sum256([]byte(id)),
		UploadAsset: UploadAsset{Original: UploadSource{
			Path:    "相册/1/photo.HEIC",
			TakenAt: time.Unix(1700000000, 0),
			Open: func(context.Context) (io.ReadCloser, error) {
				opens.Add(1)
				return io.NopCloser(strings.NewReader("identical original")), nil
			},
		}},
	}
}

func testPhotoMatch(t *testing.T) []byte {
	t.Helper()
	response, err := proto.Marshal(&generated.RemoteMatches{Field1: &generated.RemoteMatchesField1Type{
		Field2: &generated.RemoteMatchesField1TypeField2Type{
			Field2: &generated.RemoteMatchesField1TypeField2TypeField2Type{MediaKey: "present"},
		},
	}})
	if err != nil {
		t.Fatal(err)
	}
	return response
}

func testPhotoCommit(t *testing.T) []byte {
	t.Helper()
	response, err := proto.Marshal(&generated.CreateMediaItemsResponse{Item: []*generated.CreateMediaItemResponseItem{
		{ResultItem: &generated.CreateMediaItemResult{MediaKey: "uploaded"}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	return response
}

func testRunPhotoSync(t *testing.T, api *Api, path string, opts UploadOptions, full bool, entries ...PhotoLibraryEntry) PhotoSyncProgress {
	t.Helper()
	var progress PhotoSyncProgress
	err := runPhotoSync(t.Context(), api, path, opts, full, func(context.Context) (PhotoLibraryScan, error) {
		return PhotoLibraryScan{Entries: entries}, nil
	}, &progress, func(PhotoSyncProgress) {})
	if err != nil {
		t.Fatal(err)
	}
	return progress
}
