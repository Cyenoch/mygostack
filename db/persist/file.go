//go:build !js && !wasip1

package persist

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/Cyenoch/mygostack/db"
	"github.com/egoist/mygo"
)

type files struct {
	dir string
	settings
}

// OpenFile opens a private application directory. An empty dir uses the
// executable name under UserConfigDir. Bind after App.Run unless using
// WithoutWatch. Use a single Store per directory within the application.
func OpenFile(dir string, opts ...Option) (*db.Store, error) {
	if dir == "" {
		root, err := os.UserConfigDir()
		if err != nil {
			return nil, err
		}
		exe, err := os.Executable()
		if err != nil {
			return nil, err
		}
		dir = filepath.Join(root, filepath.Base(exe), "preferences")
	}
	absolute, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(absolute, 0700); err != nil {
		return nil, err
	}
	return db.NewStore(&files{absolute, configure(opts)}), nil
}
func filename(key string) string { return fmt.Sprintf("%x.json", sha256.Sum256([]byte(key))) }
func (f *files) Load(ctx context.Context, key string) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(f.dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	file, err := root.Open(filename(key))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer file.Close()
	return io.ReadAll(io.LimitReader(file, db.MaxRecordSize+1))
}
func (f *files) Save(ctx context.Context, key string, data []byte) (err error) {
	tmp, err := os.CreateTemp(f.dir, ".pending-*")
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			if cleanup := os.Remove(tmp.Name()); cleanup != nil && !errors.Is(cleanup, os.ErrNotExist) {
				err = errors.Join(err, cleanup)
			}
		}
	}()
	if _, err = tmp.Write(data); err == nil {
		err = tmp.Sync()
	}
	if err = errors.Join(err, tmp.Close(), ctx.Err()); err != nil {
		return err
	}
	if err = os.Rename(tmp.Name(), filepath.Join(f.dir, filename(key))); err != nil {
		return err
	}
	if runtime.GOOS == "windows" {
		return nil
	}
	dir, err := os.Open(f.dir)
	if err != nil {
		return err
	}
	return errors.Join(dir.Sync(), dir.Close())
}
func (f *files) Delete(ctx context.Context, key string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	err := os.Remove(filepath.Join(f.dir, filename(key)))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}
func (f *files) Watch(key string, changed func()) (func(), error) {
	if f.withoutWatch {
		return func() {}, nil
	}
	if !mygo.App.IsReady() {
		return nil, errors.New("persist: file watch requires a running MyGo application")
	}
	ctx, cancel := context.WithCancel(context.Background())
	w, err := mygo.WatchFiles(ctx, f.dir, mygo.FileWatchOptions{PollInterval: time.Second})
	if err != nil {
		cancel()
		return nil, err
	}
	name := filename(key)
	go func() {
		defer w.Close()
		for {
			events, err := w.Next(ctx)
			if err != nil {
				if ctx.Err() == nil {
					changed()
				}
				return
			}
			for _, event := range events {
				if event.Path == name || event.OldPath == name || event.Path == "." {
					changed()
					break
				}
			}
		}
	}()
	return cancel, nil
}
