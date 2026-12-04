package demokit

import (
	"errors"
	"io/fs"
	"sort"
)

// unionFS overlays primary over fallback so demo-specific templates override
// demokit's shared base.tmpl seamlessly while still supporting fs.Glob and
// template.ParseFS.
type unionFS struct {
	primary  fs.FS
	fallback fs.FS
}

// UnionFS returns an fs.FS backed by primary with fallback for missing files.
func UnionFS(primary, fallback fs.FS) fs.FS {
	return &unionFS{primary: primary, fallback: fallback}
}

func (u *unionFS) Open(name string) (fs.File, error) {
	if f, err := u.primary.Open(name); err == nil {
		return f, nil
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	return u.fallback.Open(name)
}

func (u *unionFS) Stat(name string) (fs.FileInfo, error) {
	if info, err := fs.Stat(u.primary, name); err == nil {
		return info, nil
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	return fs.Stat(u.fallback, name)
}

func (u *unionFS) ReadDir(name string) ([]fs.DirEntry, error) {
	seen := make(map[string]fs.DirEntry)
	var firstErr error
	foundAny := false

	for _, fsys := range []fs.FS{u.fallback, u.primary} {
		entries, err := fs.ReadDir(fsys, name)
		if err != nil {
			if !errors.Is(err, fs.ErrNotExist) && firstErr == nil {
				firstErr = err
			}
			continue
		}
		foundAny = true
		for _, e := range entries {
			seen[e.Name()] = e
		}
	}
	if !foundAny {
		if firstErr != nil {
			return nil, firstErr
		}
		return nil, &fs.PathError{Op: "readdir", Path: name, Err: fs.ErrNotExist}
	}

	out := make([]fs.DirEntry, 0, len(seen))
	for _, e := range seen {
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name() < out[j].Name() })
	return out, nil
}
