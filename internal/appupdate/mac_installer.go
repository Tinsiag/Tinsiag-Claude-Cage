package appupdate

import (
	"context"
	"errors"
	"net/http"
)

// MacInstaller retains the selected URL inside the client. The remote host
// only supplies its architecture, never a download location.
type MacInstaller struct {
	Version, SHA256 string
	Size            int64
	archive         asset
}

func LatestMacInstaller(ctx context.Context, arch string) (MacInstaller, error) {
	client := (Updater{}).updateClient("")
	defer client.CloseIdleConnections()
	ctx, cancel := context.WithTimeout(ctx, metadataTimeout)
	defer cancel()
	return macInstaller(ctx, client, arch)
}

func macInstaller(ctx context.Context, client *http.Client, arch string) (MacInstaller, error) {
	c, err := findReleaseFor(ctx, client, "0.0.0", "darwin", arch)
	if err != nil {
		return MacInstaller{}, err
	}
	if c == nil || c.Checksums.URL == "" {
		return MacInstaller{}, errors.New("未找到带校验清单的 macOS 正式版")
	}
	digest, err := releaseDigest(ctx, client, *c)
	if err != nil {
		return MacInstaller{}, err
	}
	return MacInstaller{Version: c.Version, SHA256: digest, Size: c.Archive.Size, archive: c.Archive}, nil
}

// Download writes only inside a private task directory supplied by the caller.
func (m MacInstaller) Download(ctx context.Context, path string, progress func(int64)) error {
	client := (Updater{}).updateClient("")
	defer client.CloseIdleConnections()
	return download(ctx, client, m.archive, m.SHA256, path, progress, func() {})
}
