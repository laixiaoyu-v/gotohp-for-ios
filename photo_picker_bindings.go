//go:build ios && bindings

package main

import (
	"context"
	"errors"

	"app/core"
)

// openPhotoPicker is a stub used only while Wails generates bindings. The real
// cgo implementation is excluded by the `bindings` build tag so the bindings
// generator never tries to parse `import "C"`.
func openPhotoPicker() {}

func scanPhotoLibrary(context.Context) (core.PhotoLibraryScan, error) {
	return core.PhotoLibraryScan{}, errors.New("相册同步仅在 iOS 应用中可用。")
}
