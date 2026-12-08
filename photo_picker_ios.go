//go:build ios && !bindings && !cli

package main

/*
#include <stdint.h>
#include <stdlib.h>

// Implemented in build/ios/photos_picker.m
void GotoHPPickPhotos(void);
void GotoHPScanPhotoLibrary(uint64_t scanID);
int32_t GotoHPRequestPhotoData(const char *assetID, int32_t resourceType, const char *filename, uint64_t streamID);
void GotoHPCancelPhotoData(int32_t requestID);
*/
import "C"

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"app/core"
)

type photoResource struct {
	Type     int32  `json:"type"`
	Filename string `json:"filename"`
}

type pickedPhoto struct {
	ID          string         `json:"id"`
	TakenAt     int64          `json:"takenAt"`
	ModifiedAt  *int64         `json:"modifiedAt"`
	CreatedAt   *int64         `json:"createdAt"`
	Original    photoResource  `json:"original"`
	PairedVideo *photoResource `json:"pairedVideo"`
}

type photoSelection struct {
	Assets      []pickedPhoto `json:"assets"`
	Message     string        `json:"message"`
	Limited     bool          `json:"limited"`
	Unavailable int           `json:"unavailable"`
}

// GotoHPOnPhotosPicked receives only descriptors, never file paths or bytes.
//
//export GotoHPOnPhotosPicked
func GotoHPOnPhotosPicked(cjson *C.char) {
	if onPhotosPicked == nil {
		return
	}
	var selection photoSelection
	if err := json.Unmarshal([]byte(C.GoString(cjson)), &selection); err != nil {
		onPhotosPicked(nil, "无法读取相册选择结果，请重新选择。")
		return
	}
	assets := make([]core.UploadAsset, 0, len(selection.Assets))
	for index, picked := range selection.Assets {
		assets = append(assets, picked.uploadAsset(index+1))
	}
	onPhotosPicked(assets, selection.Message)
}

func (picked pickedPhoto) uploadAsset(index int) core.UploadAsset {
	takenAt := time.UnixMilli(picked.TakenAt)
	asset := core.UploadAsset{Original: picked.Original.source(picked.ID, index, takenAt)}
	if picked.PairedVideo != nil {
		video := picked.PairedVideo.source(picked.ID, index, takenAt)
		asset.PairedVideo = &video
	}
	return asset
}

var photoScanID atomic.Uint64
var photoScans sync.Map // uint64 -> chan string

func scanPhotoLibrary(ctx context.Context) (core.PhotoLibraryScan, error) {
	id := photoScanID.Add(1)
	result := make(chan string, 1)
	photoScans.Store(id, result)
	defer photoScans.Delete(id)
	C.GotoHPScanPhotoLibrary(C.uint64_t(id))

	var selection photoSelection
	select {
	case <-ctx.Done():
		return core.PhotoLibraryScan{}, ctx.Err()
	case data := <-result:
		if err := json.Unmarshal([]byte(data), &selection); err != nil {
			return core.PhotoLibraryScan{}, errors.New("无法读取系统相册，请重试。")
		}
	}
	if selection.Message != "" {
		return core.PhotoLibraryScan{}, errors.New(selection.Message)
	}
	library := core.PhotoLibraryScan{
		Entries:     make([]core.PhotoLibraryEntry, 0, len(selection.Assets)),
		Limited:     selection.Limited,
		Unavailable: selection.Unavailable,
	}
	for index, picked := range selection.Assets {
		if err := ctx.Err(); err != nil {
			return core.PhotoLibraryScan{}, err
		}
		entry := core.PhotoLibraryEntry{ID: picked.ID, UploadAsset: picked.uploadAsset(index + 1)}
		if picked.ModifiedAt != nil || picked.CreatedAt != nil {
			// Include the resource names and types as well as the PhotoKit dates.
			metadata, err := json.Marshal(picked)
			if err != nil {
				return core.PhotoLibraryScan{}, err
			}
			entry.Revision = sha256.Sum256(metadata)
		}
		library.Entries = append(library.Entries, entry)
	}
	return library, nil
}

//export GotoHPPhotoLibraryScanActive
func GotoHPPhotoLibraryScanActive(scanID C.uint64_t) C.int32_t {
	if _, active := photoScans.Load(uint64(scanID)); active {
		return 1
	}
	return 0
}

//export GotoHPOnPhotoLibraryScanned
func GotoHPOnPhotoLibraryScanned(scanID C.uint64_t, json *C.char) {
	if result, active := photoScans.LoadAndDelete(uint64(scanID)); active {
		result.(chan string) <- C.GoString(json)
	}
}

func (resource photoResource) source(assetID string, selectionIndex int, takenAt time.Time) core.UploadSource {
	return core.UploadSource{
		Path:    fmt.Sprintf("相册/%d/%s", selectionIndex, path.Base(resource.Filename)),
		TakenAt: takenAt,
		Open: func(ctx context.Context) (io.ReadCloser, error) {
			return resource.open(ctx, assetID)
		},
	}
}

var photoStreamID atomic.Uint64
var photoStreams sync.Map // uint64 -> *io.PipeWriter

type photoDataReader struct {
	*io.PipeReader
	cancel context.CancelFunc
}

func (r *photoDataReader) Close() error {
	r.cancel()
	return r.PipeReader.Close()
}

func (resource photoResource) open(ctx context.Context, assetID string) (io.ReadCloser, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(ctx)
	reader, writer := io.Pipe()
	id := photoStreamID.Add(1)
	photoStreams.Store(id, writer)

	requestID := make(chan C.int32_t, 1)
	context.AfterFunc(ctx, func() {
		// Release both the reader and a possibly blocked PhotoKit callback
		// before waiting for the native request ID or calling Photos again.
		_ = writer.CloseWithError(ctx.Err())
		if _, pending := photoStreams.LoadAndDelete(id); pending {
			if request := <-requestID; request != 0 {
				C.GotoHPCancelPhotoData(request)
			}
		}
	})
	go func() {
		if ctx.Err() != nil {
			requestID <- 0
			return
		}
		idString := C.CString(assetID)
		filename := C.CString(resource.Filename)
		request := C.GotoHPRequestPhotoData(idString, C.int32_t(resource.Type), filename, C.uint64_t(id))
		C.free(unsafe.Pointer(filename))
		C.free(unsafe.Pointer(idString))
		requestID <- request
		if request == 0 {
			finishPhotoData(id, errors.New("无法开始读取相册原件。"))
		}
	}()
	return &photoDataReader{PipeReader: reader, cancel: cancel}, nil
}

//export GotoHPOnPhotoData
func GotoHPOnPhotoData(streamID C.uint64_t, data unsafe.Pointer, length C.size_t) {
	if stream, ok := photoStreams.Load(uint64(streamID)); ok {
		// NSData owns the bytes for this callback. Pipe.Write consumes the
		// chunk before returning, so it needs neither a copy nor a queue.
		_, _ = stream.(*io.PipeWriter).Write(unsafe.Slice((*byte)(data), int(length)))
	}
}

//export GotoHPOnPhotoDataDone
func GotoHPOnPhotoDataDone(streamID C.uint64_t, message *C.char) {
	var err error
	if message != nil {
		err = errors.New(C.GoString(message))
	}
	finishPhotoData(uint64(streamID), err)
}

func finishPhotoData(id uint64, err error) {
	if stream, ok := photoStreams.LoadAndDelete(id); ok {
		_ = stream.(*io.PipeWriter).CloseWithError(err)
	}
}

func openPhotoPicker() {
	C.GotoHPPickPhotos()
}
