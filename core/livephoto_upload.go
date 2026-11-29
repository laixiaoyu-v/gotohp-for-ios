package core

import (
	"context"
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
)

type livePhotoUploadAPI interface {
	FindRemoteMediaByHash(hash []byte) (string, error)
	GetUploadToken(sha1Hash string, fileSize int64) (string, error)
	uploadSourceWithProgress(ctx context.Context, source preparedUploadSource, uploadToken string, onProgress UploadProgressCallback) (ScottyFinalizeToken, error)
	CommitLivePhoto(input LivePhotoCreateRequest) (string, error)
	ReconcileLivePhoto(input LivePhotoReconcileRequest) (string, error)
}

type LivePhotoUploadOptions struct {
	Policy                     LivePhotoCommitPolicy
	SetDateFromFilename        bool
	UpdateExistingPhotosToLive bool
}

func uploadLivePhotoWithCallback(
	ctx context.Context,
	api livePhotoUploadAPI,
	asset UploadAsset,
	options LivePhotoUploadOptions,
	workerID int,
	reporter UploadReporter,
) (mediaKey string, skipped bool, err error) {
	photoPath := asset.Original.Path
	displayName := filepath.Base(photoPath) + " + " + filepath.Base(asset.PairedVideo.Path)
	reporter.ThreadStatus(ThreadStatus{
		WorkerID: workerID,
		Status:   "hashing",
		FilePath: photoPath,
		FileName: displayName,
		Message:  "Hashing Live Photo pair...",
	})

	photo, err := asset.Original.prepare(ctx, options.SetDateFromFilename)
	if err != nil {
		return "", false, fmt.Errorf("hash Live Photo still: %w", err)
	}
	video, err := asset.PairedVideo.prepare(ctx, false)
	if err != nil {
		return "", false, fmt.Errorf("hash Live Photo video: %w", err)
	}
	totalBytes := photo.size + video.size
	if photo.Open != nil {
		reporter.TotalBytesDelta(totalBytes)
	}

	reporter.ThreadStatus(ThreadStatus{
		WorkerID: workerID,
		Status:   "checking",
		FilePath: photoPath,
		FileName: displayName,
		Message:  "Checking both Live Photo components...",
	})
	photoRemoteKey, photoCheckErr := api.FindRemoteMediaByHash(photo.sha1)
	videoRemoteKey, videoCheckErr := api.FindRemoteMediaByHash(video.sha1)
	if err := ctx.Err(); err != nil {
		return "", false, err
	}
	if photoCheckErr != nil {
		return "", false, fmt.Errorf("check Live Photo still deduplication: %w", photoCheckErr)
	}
	if videoCheckErr != nil {
		return "", false, fmt.Errorf("check Live Photo video deduplication: %w", videoCheckErr)
	}
	if photoRemoteKey != "" {
		if options.UpdateExistingPhotosToLive {
			reporter.TotalBytesDelta(-photo.size)
			mediaKey, err := reconcileExistingLivePhoto(
				ctx,
				api,
				photo,
				video,
				options,
				workerID,
				displayName,
				reporter,
			)
			return mediaKey, false, err
		}
		reporter.TotalBytesDelta(-totalBytes)
		reporter.ThreadStatus(ThreadStatus{
			WorkerID: workerID,
			Status:   "skipped",
			FilePath: photoPath,
			FileName: displayName,
			Message:  "Skipped: a Live Photo component already exists remotely",
		})
		return "", true, nil
	}
	// The VideoOriginal direction has not been recovered. A standalone remote MOV
	// must not be combined with a newly uploaded still using the Phodeo request.
	if videoRemoteKey != "" {
		reporter.TotalBytesDelta(-totalBytes)
		reporter.ThreadStatus(ThreadStatus{
			WorkerID: workerID,
			Status:   "skipped",
			FilePath: photoPath,
			FileName: displayName,
			Message:  "Skipped: the Live Photo video already exists remotely",
		})
		return "", true, nil
	}

	photoToken, err := uploadLivePhotoComponent(ctx, api, photo, photoPath, 0, totalBytes, workerID, displayName, reporter)
	if err != nil {
		return "", false, fmt.Errorf("upload Live Photo still: %w", err)
	}
	videoToken, err := uploadLivePhotoComponent(ctx, api, video, photoPath, photo.size, totalBytes, workerID, displayName, reporter)
	if err != nil {
		return "", false, fmt.Errorf("upload Live Photo video: %w", err)
	}

	if err := ctx.Err(); err != nil {
		return "", false, err
	}
	reporter.ThreadStatus(ThreadStatus{
		WorkerID: workerID,
		Status:   "finalizing",
		FilePath: photoPath,
		FileName: displayName,
		Message:  "Committing linked Live Photo...",
	})
	mediaKey, err = api.CommitLivePhoto(LivePhotoCreateRequest{
		PhotoToken:       photoToken,
		VideoToken:       videoToken,
		FileName:         filepath.Base(photoPath),
		PhotoSHA1:        photo.sha1,
		VideoSHA1:        video.sha1,
		CreatedAt:        photo.timestamp,
		ModifiedAt:       photo.timestamp,
		StoragePolicy:    options.Policy.StoragePolicy,
		UploadQuality:    options.Policy.UploadQuality,
		UploadDeviceInfo: options.Policy.UploadDeviceInfo,
	})
	if err != nil {
		return "", false, fmt.Errorf("commit Live Photo: %w", err)
	}
	if mediaKey == "" {
		return "", false, fmt.Errorf("Live Photo media key not received")
	}
	return mediaKey, false, nil
}

func reconcileExistingLivePhoto(
	ctx context.Context,
	api livePhotoUploadAPI,
	photo preparedUploadSource,
	video preparedUploadSource,
	options LivePhotoUploadOptions,
	workerID int,
	displayName string,
	reporter UploadReporter,
) (string, error) {
	reporter.ThreadStatus(ThreadStatus{
		WorkerID: workerID,
		Status:   "uploading",
		FilePath: photo.Path,
		FileName: displayName,
		Message:  "Uploading Live Photo video for existing photo...",
	})
	videoToken, err := uploadLivePhotoComponent(
		ctx,
		api,
		video,
		photo.Path,
		0,
		video.size,
		workerID,
		displayName,
		reporter,
	)
	if err != nil {
		return "", fmt.Errorf("upload Live Photo video for existing photo: %w", err)
	}

	if err := ctx.Err(); err != nil {
		return "", err
	}
	reporter.ThreadStatus(ThreadStatus{
		WorkerID: workerID,
		Status:   "finalizing",
		FilePath: photo.Path,
		FileName: displayName,
		Message:  "Updating existing photo to Live...",
	})
	mediaKey, err := api.ReconcileLivePhoto(LivePhotoReconcileRequest{
		VideoToken:       videoToken,
		FileName:         filepath.Base(video.Path),
		PhotoSHA1:        photo.sha1,
		VideoSHA1:        video.sha1,
		CreatedAt:        photo.timestamp,
		ModifiedAt:       photo.timestamp,
		StoragePolicy:    options.Policy.StoragePolicy,
		UploadQuality:    options.Policy.UploadQuality,
		UploadDeviceInfo: options.Policy.UploadDeviceInfo,
	})
	if err != nil {
		return "", fmt.Errorf("update existing photo to Live: %w", err)
	}
	if mediaKey == "" {
		return "", fmt.Errorf("updated Live Photo media key not received")
	}
	return mediaKey, nil
}

func uploadLivePhotoComponent(
	ctx context.Context,
	api livePhotoUploadAPI,
	source preparedUploadSource,
	progressPath string,
	completedBytes int64,
	totalBytes int64,
	workerID int,
	displayName string,
	reporter UploadReporter,
) (ScottyFinalizeToken, error) {
	if err := ctx.Err(); err != nil {
		return ScottyFinalizeToken{}, err
	}
	uploadSession, err := api.GetUploadToken(base64.StdEncoding.EncodeToString(source.sha1), source.size)
	if err != nil {
		return ScottyFinalizeToken{}, err
	}
	progress := func(bytesUploaded, _ int64, attempt int) {
		message := "Uploading Live Photo pair..."
		if attempt > 1 {
			message = fmt.Sprintf("Retrying Live Photo component (attempt %d)...", attempt)
		}
		reporter.ThreadStatus(ThreadStatus{
			WorkerID:      workerID,
			Status:        "uploading",
			FilePath:      progressPath,
			FileName:      displayName,
			Message:       message,
			BytesUploaded: completedBytes + bytesUploaded,
			BytesTotal:    totalBytes,
			Attempt:       attempt,
		})
	}
	return api.uploadSourceWithProgress(ctx, source, uploadSession, progress)
}

func removeLivePhotoFiles(photoPath, videoPath string) error {
	for _, path := range []string{videoPath, photoPath} {
		if err := os.Remove(path); err != nil {
			return fmt.Errorf("Live Photo uploaded but failed to delete %s: %w", filepath.Base(path), err)
		}
	}
	return nil
}
