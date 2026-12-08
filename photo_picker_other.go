//go:build !ios

package main

import (
	"context"
	"errors"

	"app/core"
)

// openPhotoPicker is a no-op on desktop platforms. The iOS implementation lives
// in photo_picker_ios.go.
func openPhotoPicker() {}

func scanPhotoLibrary(context.Context) (core.PhotoLibraryScan, error) {
	return core.PhotoLibraryScan{}, errors.New("相册同步仅在 iOS 应用中可用。")
}
