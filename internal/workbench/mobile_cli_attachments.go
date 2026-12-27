package workbench

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"image"
	"net/http"
	"path"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/google/uuid"

	"github.com/Lee-xeo/Claude-Cage/internal/transfermeta"
)

// What a phone adds to a message arrives in pieces that fit the encrypted
// link and is kept in memory until complete. It is then cleaned of everything
// but its content and stored in the environment, never in the project.
const (
	maxMobileAttachment   = 10 << 20 // a picture, which the phone has made smaller
	maxMobileFile         = 20 << 20
	maxMobileAttachments  = 6
	mobileAttachmentLanes = 4 // pieces a phone may have on their way at once
	mobileAttachmentIdle  = 2 * time.Minute
)

type mobileAttachment struct {
	owner  string // the session, or the chat of Claude Desktop
	phone  context.Context
	name   string // of a file; a picture has none
	size   int64
	pieces map[int64][]byte // by offset; they arrive in any order
	got    int64
	expire *time.Timer
}

type mobileAttachments struct {
	mu      sync.Mutex
	uploads map[string]*mobileAttachment
}

// add keeps a piece. One that was sent again changes nothing.
func (up *mobileAttachment) add(offset int64, piece []byte) bool {
	size := int64(len(piece))
	if size == 0 || size > mobileDesktopUploadMaxChunk || offset < 0 || offset > up.size-size {
		return false
	}
	if known, ok := up.pieces[offset]; ok {
		return bytes.Equal(known, piece)
	}
	if up.got > up.size-size {
		return false
	}
	if up.pieces == nil {
		up.pieces = map[int64][]byte{}
	}
	up.pieces[offset], up.got = piece, up.got+size
	return true
}

// whole joins the pieces, or returns nil if they leave a gap or overlap.
func (up *mobileAttachment) whole() []byte {
	if up.got != up.size {
		return nil
	}
	data := make([]byte, 0, up.size)
	for int64(len(data)) < up.size {
		piece := up.pieces[int64(len(data))]
		if piece == nil {
			return nil
		}
		data = append(data, piece...)
	}
	return data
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
	data, err = transfermeta.CleanAttachment("image."+extension, data)
	return data, extension, err
}

// cleanAttachedFile removes what a file tells about its owner besides its
// content. Whether unsupported formats may pass is a setting for transfers
// on the computer; a phone's file is always cleaned or refused.
func cleanAttachedFile(name string, data []byte) (string, []byte, error) {
	name = attachedFileName(name)
	clean, err := transfermeta.CleanAttachment(name, data)
	switch {
	case errors.Is(err, transfermeta.ErrOpaque), errors.Is(err, transfermeta.ErrLegacyOffice):
		return "", nil, err
	case err != nil:
		return "", nil, errors.New("这个文件里的定位、作者、时间等信息无法安全清除，没有发送。可以先转成 JPG、PDF、MP4 或 docx 再试。")
	}
	// Cameras name a recording after the moment it was made.
	if kind := transfermeta.AttachmentMedia(name, clean); kind != "" {
		name = kind + strings.ToLower(path.Ext(name))
	}
	return name, clean, nil
}

// attachedFileName keeps a readable name that is safe as a file and inside
// the tag that names it in a message.
func attachedFileName(name string) string {
	name = path.Base(strings.ReplaceAll(strings.ToValidUTF8(name, ""), "\\", "/"))
	name = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || strings.ContainsRune(`/"<>|?*:`, r) || unicode.Is(unicode.Cf, r) {
			return '_'
		}
		return r
	}, name)
	extension := path.Ext(name)
	if len([]rune(extension)) > 12 {
		extension = ""
	}
	stem := strings.Trim(strings.TrimSuffix(name, extension), ". ")
	extension = strings.TrimRight(extension, ". ")
	for len([]rune(stem)) > 80 || len(stem)+len(extension) > 180 {
		runes := []rune(stem)
		stem = strings.TrimRight(string(runes[:len(runes)-1]), ". ")
	}
	if stem == "" {
		stem = "file"
	}
	return stem + extension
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
		http.Error(w, "此会话不支持添加附件", http.StatusConflict)
		return
	}
	s.receiveAttachment(w, r, req, view.ID, view.mediaCLI)
}

// receiveAttachment takes one piece of an upload. The last one stores the
// cleaned file in the environment under folder and answers with its path.
func (s *Server) receiveAttachment(w http.ResponseWriter, r *http.Request, req mobileDesktopUploadRequest, owner, folder string) {
	phone := s.pairedPhoneRoom(r)
	a := &s.mobileAttachments
	gone := func() { http.Error(w, "上传已中断，请重新添加", http.StatusGone) }
	switch req.Op {
	case "start":
		limit, message := int64(maxMobileAttachment), "单张图片不能超过 10 MB"
		if req.Name != "" {
			limit, message = maxMobileFile, "单个文件不能超过 20 MB"
		}
		if req.Size <= 0 || req.Size > limit || len(req.Name) > 1024 {
			http.Error(w, message, http.StatusBadRequest)
			return
		}
		a.mu.Lock()
		defer a.mu.Unlock()
		if len(a.uploads) >= maxMobileAttachments {
			http.Error(w, "同时上传的附件太多，请稍后再试", http.StatusTooManyRequests)
			return
		}
		if a.uploads == nil {
			a.uploads = map[string]*mobileAttachment{}
		}
		id := uuid.NewString()
		a.uploads[id] = &mobileAttachment{owner: owner, phone: phone, name: req.Name, size: req.Size,
			expire: time.AfterFunc(mobileAttachmentIdle, func() { a.take(id) })}
		jsonReply(w, map[string]any{"upload_id": id, "chunk_size": mobileDesktopUploadChunkSize, "parallel": mobileAttachmentLanes})
	case "chunk":
		raw, err := base64.StdEncoding.Strict().DecodeString(req.Data)
		a.mu.Lock()
		defer a.mu.Unlock()
		up := a.uploads[req.UploadID]
		if up == nil || up.owner != owner || up.phone != phone {
			gone()
			return
		}
		if err != nil || !up.add(req.Offset, raw) {
			http.Error(w, "上传的分片无效，请重新添加", http.StatusConflict)
			return
		}
		up.expire.Reset(mobileAttachmentIdle)
		jsonReply(w, map[string]any{"upload_id": req.UploadID, "received": up.got})
	case "cancel", "finish":
		up := a.take(req.UploadID)
		if req.Op == "cancel" {
			jsonReply(w, map[string]bool{"ok": true})
			return
		}
		if up == nil || up.owner != owner || up.phone != phone {
			gone()
			return
		}
		received := up.whole()
		if received == nil {
			gone()
			return
		}
		number := strings.ReplaceAll(uuid.NewString(), "-", "")
		var stored string
		var data []byte
		if up.name == "" {
			clean, extension, err := cleanAttachment(received)
			if err != nil {
				http.Error(w, err.Error(), http.StatusUnsupportedMediaType)
				return
			}
			stored, data = number+"."+extension, clean
		} else {
			name, clean, err := cleanAttachedFile(up.name, received)
			if err != nil {
				http.Error(w, err.Error(), http.StatusUnsupportedMediaType)
				return
			}
			stored, data = number+"/"+name, clean
		}
		var reply struct {
			Path string `json:"path"`
		}
		if err := s.runCLIChannel(r.Context(), "attach", map[string]any{"cli_id": folder, "name": stored, "data": data, "temporary": folder == chatAttachments}, &reply); err != nil {
			http.Error(w, err.Error(), http.StatusServiceUnavailable)
			return
		}
		if !strings.HasSuffix(reply.Path, "/"+stored) {
			http.Error(w, "附件未能保存，请重试", http.StatusServiceUnavailable)
			return
		}
		jsonReply(w, map[string]any{"ok": true, "path": reply.Path, "name": path.Base(stored)})
	default:
		http.Error(w, "上传操作无效", http.StatusBadRequest)
	}
}
