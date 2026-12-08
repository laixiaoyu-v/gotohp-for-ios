//go:build !cli

package main

import (
	"embed"
	"fmt"
	"log"
	"os"
	"runtime"
	"strings"

	"app/core"
	"app/internal/cli"
	"app/internal/gui"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
)

//go:embed all:frontend/dist
var assets embed.FS

var title = "gotohp v" + getAppVersion()

// onPhotosPicked hands the native iOS selection directly to the uploader.
var onPhotosPicked func(assets []core.UploadAsset, message string)

func main() {
	// Run the CLI when the arguments name one of its commands; otherwise start the GUI.
	if cli.IsCLIInvocation(os.Args[1:]) {
		os.Exit(cli.Run(os.Args[1:], cli.Info{
			ExecutableName: "gotohp",
			HasGUI:         true,
			Version:        getAppVersion(),
		}))
	}

	runGUI()
}

func runGUI() {
	normalizeFrontendDevServerURL()

	// Match the web theme and the LaunchBackground asset in the iOS bundle.
	iosBackground := application.NewRGB(0x09, 0x09, 0x0b)
	configManager := &core.ConfigManager{}
	wailsApp := application.New(application.Options{
		Name:        "gotohp",
		Description: "Google Photos unofficial client",
		Services: []application.Service{
			application.NewService(configManager),
		},
		Assets: application.AssetOptions{
			Handler: application.BundledAssetFileServer(assets),
		},
		Mac: application.MacOptions{
			ApplicationShouldTerminateAfterLastWindowClosed: true,
		},
		IOS: application.IOSOptions{
			BackgroundColour: iosBackground,
		},
	})

	windowOptions := application.WebviewWindowOptions{
		Title:               title,
		Frameless:           false,
		Width:               400,
		Height:              600,
		EnableFileDrop:      true,
		DisableResize:       true,
		MaximiseButtonState: application.ButtonDisabled,
		BackgroundType:      application.BackgroundTypeTranslucent,
		Mac: application.MacWindow{
			InvisibleTitleBarHeight: 0,
			Backdrop:                application.MacBackdropTranslucent,
			TitleBar:                application.MacTitleBarHiddenInset,
		},
		URL: "/",
	}
	if runtime.GOOS == "ios" {
		windowOptions.BackgroundType = application.BackgroundTypeSolid
		windowOptions.BackgroundColour = iosBackground
		application.Mobile.SetStatusBar(`{"style":"light","hidden":false}`)
	}
	window := wailsApp.Window.NewWithOptions(windowOptions)

	uploadManager := core.NewUploadManager(gui.NewWailsReporter(wailsApp), wailsApp.Logger)
	onPhotosPicked = func(assets []core.UploadAsset, message string) {
		if message != "" {
			wailsApp.Event.Emit("photo-picker-error", message)
		}
		if len(assets) > 0 {
			uploadManager.UploadPhotoLibrary(assets, configManager.SessionUploadOptions())
		}
	}

	// Listen for upload cancel event
	wailsApp.Event.On("uploadCancel", func(e *application.CustomEvent) {
		uploadManager.Cancel()
	})

	// iOS-only: open the system Photos picker via the native bridge.
	wailsApp.Event.On("openPhotoPicker", func(e *application.CustomEvent) {
		if !uploadManager.IsRunning() {
			openPhotoPicker()
		}
	})
	if runtime.GOOS == "ios" {
		wailsApp.Event.On("startPhotoSync", func(e *application.CustomEvent) {
			request, ok := e.Data.(core.StartPhotoSyncEvent)
			if !ok {
				wailsApp.Event.Emit("photo-sync-start-error", "无法读取同步请求，请重试。")
				return
			}
			opts := configManager.SessionUploadOptions()
			opts.Api.Account = request.Account
			if err := uploadManager.SyncPhotoLibrary(opts, request.Full, scanPhotoLibrary, func(progress core.PhotoSyncProgress) {
				wailsApp.Event.Emit("photo-sync-progress", progress)
			}); err != nil {
				wailsApp.Event.Emit("photo-sync-start-error", err.Error())
			}
		})
	}

	window.OnWindowEvent(events.Common.WindowFilesDropped, func(event *application.WindowEvent) {
		paths := event.Context().DroppedFiles()
		dropTarget := event.Context().DropTargetDetails()

		var dropZone string
		if dropTarget != nil {
			dropZone = dropTarget.Attributes["data-drop-zone"]
			wailsApp.Logger.Info("Drop target detected",
				"dropZone", dropZone,
				"elementID", dropTarget.ElementID)
		}

		// Emit event to frontend with drop details
		wailsApp.Event.Emit("files-dropped", core.FilesDroppedEvent{
			Files:    paths,
			DropZone: dropZone,
		})
	})

	// Listen for upload request from frontend (after drop zone is determined)
	wailsApp.Event.On("startUpload", func(e *application.CustomEvent) {
		if data, ok := e.Data.(core.StartUploadEvent); ok {
			wailsApp.Logger.Info("Starting upload", "fileCount", len(data.Files))
			uploadManager.Upload(data.Files, configManager.SessionUploadOptions())
		} else {
			wailsApp.Logger.Error("startUpload: unexpected data type", "type", fmt.Sprintf("%T", e.Data))
		}
	})

	err := wailsApp.Run()
	if err != nil {
		log.Fatal(err)
	}
}

func normalizeFrontendDevServerURL() {
	const envName = "FRONTEND_DEVSERVER_URL"

	value := os.Getenv(envName)
	value = strings.Replace(value, "http://localhost:", "http://127.0.0.1:", 1)
	value = strings.Replace(value, "https://localhost:", "https://127.0.0.1:", 1)
	if value != os.Getenv(envName) {
		_ = os.Setenv(envName, value)
	}
}
