package ingest

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"magnetharvester/internal/classifier"
	"magnetharvester/internal/model"
	"strings"
	"time"
)

// A v1-only archive has no raw info dictionary. Its surrogate key must never
// be advertised as v2, nor enter the crawler's verified known-hash cache.
func (s *Service) indexImport(ctx context.Context, m model.Import, h string) (model.Torrent, error) {
	var t model.Torrent
	if s.cfg.Mode != "full" || strings.TrimSpace(m.Name) == "" || m.Magnet != "" {
		return t, model.ErrInvalid
	}
	now := time.Now().UTC()
	t = model.Torrent{Unverified: true, Name: m.Name, TotalSize: m.TotalSize, Private: m.Private, Scope: m.Scope, Source: m.Source, Category: "other", Hint: m.Hint, FirstSeen: now, LastSeen: now, V2: m.HashV2}
	if len(h) == 40 {
		t.V1 = h
	} else if t.V2 != "" && t.V2 != h {
		return t, model.ErrInvalid
	} else {
		t.V2 = h
	}
	if t.V2 != "" {
		if len(t.V2) != 64 {
			return t, model.ErrInvalid
		}
		if _, err := hex.DecodeString(t.V2); err != nil {
			return t, model.ErrInvalid
		}
		t.ID = t.V2
	} else {
		id := sha256.Sum256([]byte("archive:" + h))
		t.ID = hex.EncodeToString(id[:])
	}
	for _, k := range blockKeys(t) {
		if s.denied(k) {
			return t, model.ErrBlocked
		}
	}
	if t.Hint != nil {
		if err := classifier.ApplyHint(&t); err != nil {
			return t, err
		}
	}
	drop, err := s.evaluate(ctx, &t, model.ReprocessOptions{APIsDisabled: true})
	if err != nil {
		return t, err
	}
	if drop {
		return t, model.ErrBlocked
	}
	if t.Hint != nil {
		if err := classifier.ApplyHint(&t); err != nil {
			return t, err
		}
	}
	switch t.ContentType {
	case "movie", "tv_show", "xxx":
		t.Category = "video"
	case "music", "audiobook":
		t.Category = "audio"
	case "comic", "ebook":
		t.Category = "book"
	case "game", "software":
		t.Category = "software"
	}
	return t, nil
}
