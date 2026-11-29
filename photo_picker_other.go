//go:build !ios

package main

// openPhotoPicker is a no-op on desktop platforms. The iOS implementation lives
// in photo_picker_ios.go.
func openPhotoPicker() {}
