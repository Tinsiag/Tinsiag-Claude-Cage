package workbench

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"image"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/Lee-xeo/Claude-Cage/internal/transfermeta"
)

// Pictures for a Claude Code session arrive in pieces that fit the encrypted
// link and are kept in memory until complete. They are then stored with the
// session in the environment, never in the project.
const (
	maxMobileAttachment  = 10 << 20
	maxMobileAttachments = 6
	mobileAttachmentIdle = 2 * time.Minute
)

type mobileAttachment struct {
	session string
	phone   context.Context
	size    int64
	data    []byte
	expire  *time.Timer
}

type mobileAttachments struct {
	mu      sync.Mutex
	uploads map[string]*mobileAttachment
}

func (a *mobileAttachments) take(id string) *mobileAttachment {
	a.mu.Lock()
	defer a.mu.Unlock()
	up := a.uploads[id]
	if up != nil {
		up.expire.Stop()
		delete(a.uploads, id)
	}
	return up
}

func cleanAttachment(data []byte) ([]byte, string, error) {
	extension := map[string]string{"image/png": "png", "image/jpeg": "jpg"}[http.DetectContentType(data)]
	if extension == "" {
		return nil, "", errors.New("只支持 PNG 和 JPEG 图片")
	}
	config, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || config.Width <= 0 || config.Height <= 0 || int64(config.Width)*int64(config.Height) > maxImagePixels {
		return nil, "", errors.New("图片尺寸无效，且不能超过 4000 万像素")
	}
	if _, _, err := image.Decode(bytes.NewReader(data)); err != nil {
		return nil, "", errors.New("图片已损坏，请重新选择图片")
	}
	// A photo can name where it was taken.
	data, err = transfermeta.SanitizeBytes("image."+extension, data)
	return data, extension, err
}

func (s *Server) mobileSessionAttachment(w http.ResponseWriter, r *http.Request) {
	var req mobileDesktopUploadRequest
	if !readJSON(w, r, &req, 72<<10) {
		return
	}
	view, terminal, ok := s.authorizedMobileSessionRecord(w, r)
	if !ok {
		return
	}
	if !terminal || view.Archived {
		http.Error(w, "此会话不支持添加图片", http.StatusConflict)
		return
	}
	phone := s.pairedPhoneRoom(r)
	a := &s.mobileAttachments
	gone := func() { http.Error(w, "图片上传已中断，请重新添加", http.StatusGone) }
	switch req.Op {
	case "start":
		if req.Size <= 0 || req.Size > maxMobileAttachment {
			http.Error(w, "单张图片不能超过 10 MB", http.StatusBadRequest)
			return
		}
		a.mu.Lock()
		defer a.mu.Unlock()
		if len(a.uploads) >= maxMobileAttachments {
			http.Error(w, "同时上传的图片太多，请稍后再试", http.StatusTooManyRequests)
			return
		}
		if a.uploads == nil {
			a.uploads = map[string]*mobileAttachment{}
		}
		id := uuid.NewString()
		a.uploads[id] = &mobileAttachment{session: view.ID, phone: phone, size: req.Size,
			expire: time.AfterFunc(mobileAttachmentIdle, func() { a.take(id) })}
		jsonReply(w, map[string]any{"upload_id": id, "chunk_size": mobileDesktopUploadChunkSize})
	case "chunk":
		raw, err := base64.StdEncoding.Strict().DecodeString(req.Data)
		a.mu.Lock()
		defer a.mu.Unlock()
		up := a.uploads[req.UploadID]
		if up == nil || up.session != view.ID || up.phone != phone {
			gone()
			return
		}
		if err != nil || len(raw) == 0 || len(raw) > mobileDesktopUploadMaxChunk || req.Offset != int64(len(up.data)) || req.Offset+int64(len(raw)) > up.size {
			http.Error(w, "图片分片无效，请重新添加", http.StatusConflict)
			return
		}
		up.data = append(up.data, raw...)
		up.expire.Reset(mobileAttachmentIdle)
		jsonReply(w, map[string]any{"upload_id": req.UploadID, "received": len(up.data)})
	case "cancel", "finish":
		up := a.take(req.UploadID)
		if req.Op == "cancel" {
			jsonReply(w, map[string]bool{"ok": true})
			return
		}
		if up == nil || up.session != view.ID || up.phone != phone || int64(len(up.data)) != up.size {
			gone()
			return
		}
		data, extension, err := cleanAttachment(up.data)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnsupportedMediaType)
			return
		}
		var stored struct {
			Path string `json:"path"`
		}
		name := strings.ReplaceAll(uuid.NewString(), "-", "") + "." + extension
		if err := s.runCLIChannel(r.Context(), "attach", map[string]any{"cli_id": view.mediaCLI, "name": name, "data": data}, &stored); err != nil {
			http.Error(w, err.Error(), http.StatusServiceUnavailable)
			return
		}
		if !strings.HasSuffix(stored.Path, "/"+name) {
			http.Error(w, "图片未能保存，请重试", http.StatusServiceUnavailable)
			return
		}
		jsonReply(w, map[string]any{"ok": true, "path": stored.Path})
	default:
		http.Error(w, "图片上传操作无效", http.StatusBadRequest)
	}
}
