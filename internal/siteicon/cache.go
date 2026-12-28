package siteicon

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// meta is what the cache keeps beside an icon: <host>.json, and <host>.img
// when the site had one. The host is a Registrable
// one, the domain that was asked, so it is a safe file name.
type meta struct {
	Fetched time.Time `json:"fetched"`
	Type    string    `json:"type,omitempty"` // empty: the site had no icon Semper can show
}

type entry struct {
	icon Icon
	err  error
}

// cached is host's answer while it is fresh: TTL for an icon, NegativeTTL
// for none.
func (s *Service) cached(host string) (entry, bool) {
	if s.o.Dir == "" {
		return entry{}, false
	}
	raw, err := os.ReadFile(filepath.Join(s.o.Dir, host+".json"))
	if err != nil {
		return entry{}, false
	}
	var m meta
	if json.Unmarshal(raw, &m) != nil {
		return entry{}, false
	}
	age := s.o.Now().Sub(m.Fetched)
	if m.Type == "" {
		if age < 0 || age >= NegativeTTL {
			return entry{}, false
		}
		return entry{err: ErrNoIcon}, true
	}
	if age < 0 || age >= TTL {
		return entry{}, false
	}
	data, err := os.ReadFile(filepath.Join(s.o.Dir, host+".img"))
	if err != nil || len(data) == 0 || len(data) > MaxBytes {
		return entry{}, false
	}
	return entry{icon: Icon{Type: m.Type, Data: data}}, true
}

// keep writes host's answer, the icon first, so a reader never finds a
// fresh .json without its .img. A failure is logged: the next ask fetches again.
func (s *Service) keep(host string, icon Icon, ok bool) {
	if s.o.Dir == "" {
		return
	}
	if err := s.write(host, icon, ok); err != nil {
		s.o.Logger.Warn("could not keep a site icon", "host", host, "err", err)
	}
}

func (s *Service) write(host string, icon Icon, ok bool) error {
	if err := os.MkdirAll(s.o.Dir, 0o700); err != nil {
		return err
	}
	m := meta{Fetched: s.o.Now().UTC()}
	if ok {
		m.Type = icon.Type
		if err := writeFile(s.o.Dir, host+".img", icon.Data); err != nil {
			return err
		}
	} else {
		os.Remove(filepath.Join(s.o.Dir, host+".img"))
	}
	raw, err := json.Marshal(m)
	if err != nil {
		return err
	}
	return writeFile(s.o.Dir, host+".json", raw)
}

func writeFile(dir, name string, data []byte) error {
	tmp, err := os.CreateTemp(dir, ".icon-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return fmt.Errorf("write %s: %w", name, err)
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), filepath.Join(dir, name))
}
