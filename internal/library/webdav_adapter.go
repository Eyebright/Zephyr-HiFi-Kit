package library

import (
	"context"

	"hifihub/server/internal/webdav"
)

// webdavClient wraps a *webdav.Client to implement RemoteClient. The webdav
// package is the existing implementation; this adapter lets the scan pipeline
// treat it the same way it treats Baidu and OneDrive.
type webdavClient struct {
	c          *webdav.Client
	incomplete bool
}

// newWebdavClient adapts a webdav.Client to the RemoteClient interface.
func newWebdavClient(c *webdav.Client) RemoteClient {
	return &webdavClient{c: c}
}

func (w *webdavClient) List(ctx context.Context, dir string) ([]RemoteEntry, error) {
	entries, err := w.c.List(ctx, dir)
	if err != nil {
		return nil, err
	}
	out := make([]RemoteEntry, len(entries))
	for i, e := range entries {
		out[i] = remoteEntryFromWebdav(e)
	}
	return out, nil
}

func (w *webdavClient) ListTree(ctx context.Context, fn func(RemoteEntry) error) (int, error) {
	w.incomplete = false
	n, err := w.c.ListTree(ctx, func(e webdav.Entry) error {
		return fn(remoteEntryFromWebdav(e))
	})
	w.incomplete = w.c.Incomplete()
	return n, err
}

func (w *webdavClient) Open(ctx context.Context, path string) (RemoteObject, error) {
	obj, err := w.c.Open(ctx, path)
	if err != nil {
		return nil, err
	}
	return &webdavObject{obj}, nil
}

func (w *webdavClient) Stat(ctx context.Context, path string) (RemoteEntry, error) {
	e, err := w.c.Stat(ctx, path)
	if err != nil {
		return RemoteEntry{}, err
	}
	return remoteEntryFromWebdav(e), nil
}

func (w *webdavClient) Incomplete() bool {
	return w.incomplete || w.c.Incomplete()
}

func (w *webdavClient) Close() {
	w.c.Close()
}

func remoteEntryFromWebdav(e webdav.Entry) RemoteEntry {
	return RemoteEntry{
		Path:  e.Path,
		Name:  e.Name,
		IsDir: e.IsDir,
		Size:  e.Size,
		Mtime: e.Mtime,
	}
}

// webdavObject wraps a *webdav.Object to implement RemoteObject.
type webdavObject struct {
	obj *webdav.Object
}

func (o *webdavObject) Read(p []byte) (int, error) {
	return o.obj.Read(p)
}

func (o *webdavObject) ReadAt(p []byte, off int64) (int, error) {
	return o.obj.ReadAt(p, off)
}

func (o *webdavObject) Close() error {
	return o.obj.Close()
}

func (o *webdavObject) Size() int64 {
	return o.obj.Size()
}
