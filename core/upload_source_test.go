package core

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/base64"
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"app/generated"

	"google.golang.org/protobuf/proto"
)

type uploadTestTransport func(*http.Request) *http.Response

func (transport uploadTestTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	defer func() { _ = req.Body.Close() }()
	return transport(req), nil
}

func streamUploadTestAPI(transport uploadTestTransport) *Api {
	return &Api{
		client:            &http.Client{Transport: transport},
		authResponseCache: map[string]string{"Auth": "test", "Expiry": strconv.FormatInt(time.Now().Add(time.Hour).Unix(), 10)},
		androidAPIVersion: 28,
		model:             "Pixel XL",
		make:              "Google",
	}
}

func TestStreamUploadReopensAfterIncompleteAttempt(t *testing.T) {
	const original = "original video bytes"
	const finalize = "\x08\x02\x12\x01v"
	opens := 0
	source := UploadSource{
		Path: "相册/1/IMG_0010.MOV",
		Open: func(context.Context) (io.ReadCloser, error) {
			opens++
			return io.NopCloser(strings.NewReader(original)), nil
		},
	}
	prepared, err := source.prepare(t.Context(), false)
	if err != nil {
		t.Fatal(err)
	}

	attempts := 0
	api := streamUploadTestAPI(func(req *http.Request) *http.Response {
		attempts++
		if attempts == 1 {
			if _, err := io.CopyN(io.Discard, req.Body, 4); err != nil {
				t.Fatal(err)
			}
		} else {
			data, err := io.ReadAll(req.Body)
			if err != nil || string(data) != original {
				t.Fatalf("retry data = %q, error = %v", data, err)
			}
		}
		// A successful response before EOF must not finalize a partial upload.
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(finalize))}
	})
	token, err := api.uploadSourceWithProgress(t.Context(), prepared, "test", nil)
	if err != nil || string(token.Raw) != finalize || opens != 3 || attempts != 2 {
		t.Fatalf("token = %x, opens = %d, attempts = %d, error = %v", token.Raw, opens, attempts, err)
	}
}

func TestStreamedLivePhotoCommitsBothOriginals(t *testing.T) {
	const stillBytes, videoBytes = "original still bytes", "original motion bytes"
	const stillToken, videoToken = "\x08\x02\x12\x01p", "\x08\x02\x12\x01v"
	stillHash, videoHash := sha1.Sum([]byte(stillBytes)), sha1.Sum([]byte(videoBytes))
	captureTime := time.Unix(1700000000, 125000000)
	makeSource := func(filename, contents string) UploadSource {
		return UploadSource{
			Path:    "相册/1/" + filename,
			TakenAt: captureTime,
			Open: func(context.Context) (io.ReadCloser, error) {
				return io.NopCloser(strings.NewReader(contents)), nil
			},
		}
	}
	video := makeSource("PAIRED.MOV", videoBytes)
	live := UploadAsset{Original: makeSource("IMG_0011.HEIC", stillBytes), PairedVideo: &video}

	response, err := proto.Marshal(&generated.CreateMediaItemsResponse{Item: []*generated.CreateMediaItemResponseItem{
		{ResultItem: &generated.CreateMediaItemResult{MediaKey: "live-photo"}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	api := streamUploadTestAPI(func(req *http.Request) *http.Response {
		data, err := io.ReadAll(req.Body)
		if err != nil {
			t.Fatal(err)
		}
		resp := &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: http.NoBody}
		switch {
		case req.URL.String() == photosCreateMediaItemsEndpoint:
			var commit generated.CreateMediaItemsRequest
			if err := proto.Unmarshal(data, &commit); err != nil {
				t.Fatal(err)
			}
			if len(commit.BlueprintArray) != 1 {
				t.Fatalf("got %d media items, want one Live Photo", len(commit.BlueprintArray))
			}
			item := commit.BlueprintArray[0]
			if item.GetFileName() != "IMG_0011.HEIC" || !bytes.Equal(item.GetSourceSha1(), stillHash[:]) || string(item.GetUploadToken()) != stillToken ||
				!bytes.Equal(item.GetLivePhotoInfo().GetVideoSourceSha1(), videoHash[:]) || string(item.GetLivePhotoInfo().GetVideoUploadToken()) != videoToken {
				t.Fatalf("commit did not link the original still and video: %v", item)
			}
			if item.GetFilesystemCreateTime().GetSeconds() != captureTime.Unix() {
				t.Fatalf("commit capture time = %v", item.GetFilesystemCreateTime())
			}
			resp.Body = io.NopCloser(bytes.NewReader(response))
		case req.Method == http.MethodPut:
			switch {
			case req.URL.Query().Get("upload_id") == "still" && string(data) == stillBytes:
				resp.Body = io.NopCloser(strings.NewReader(stillToken))
			case req.URL.Query().Get("upload_id") == "video" && string(data) == videoBytes:
				resp.Body = io.NopCloser(strings.NewReader(videoToken))
			default:
				t.Fatalf("unexpected upload bytes: %q", data)
			}
		case req.URL.Host == "photos.googleapis.com":
			size := req.Header.Get("X-Upload-Content-Length")
			switch req.Header.Get("X-Goog-Hash") {
			case "sha1=" + base64.StdEncoding.EncodeToString(stillHash[:]):
				if size != strconv.Itoa(len(stillBytes)) {
					t.Fatalf("still upload length = %q", size)
				}
				resp.Header.Set("X-GUploader-UploadID", "still")
			case "sha1=" + base64.StdEncoding.EncodeToString(videoHash[:]):
				if size != strconv.Itoa(len(videoBytes)) {
					t.Fatalf("video upload length = %q", size)
				}
				resp.Header.Set("X-GUploader-UploadID", "video")
			default:
				t.Fatalf("unexpected original SHA-1: %q", req.Header.Get("X-Goog-Hash"))
			}
		default:
			// An empty protobuf response means the component was not found.
		}
		return resp
	})
	key, skipped, err := uploadWorkItem(t.Context(), api, live, UploadOptions{DeleteFromHost: true}, 0, NopReporter{})
	if err != nil || key != "live-photo" || skipped {
		t.Fatalf("media key = %q, skipped = %v, error = %v", key, skipped, err)
	}
}
