package model

import (
	"path"
	"strings"
)

func fileCategory(name string) string {
	switch strings.ToLower(path.Ext(name)) {
	case ".mkv", ".mp4", ".avi", ".m4v", ".webm", ".flv", ".mov", ".wmv", ".m2ts", ".ts", ".mpeg", ".mpg":
		return "video"
	case ".flac", ".mp3", ".wav", ".aac", ".m4a", ".opus", ".ogg", ".ape", ".alac":
		return "audio"
	case ".pdf", ".epub", ".mobi", ".azw3", ".cbz", ".cbr", ".djvu":
		return "book"
	case ".iso", ".exe", ".msi", ".apk", ".deb", ".rpm", ".dmg", ".pkg", ".appimage":
		return "software"
	case ".jpg", ".jpeg", ".webp", ".png", ".avif", ".bmp", ".heic", ".gif":
		return "image"
	}
	return "other"
}

// Classify weights recognizable file types by bytes before the retained-file
// cap is applied. Deterministic tie breaking keeps equal versions identical.
func Classify(name string, files []File) string {
	scores := map[string]uint64{}
	winner := fileCategory(name)
	for _, f := range files {
		k := fileCategory(f.Path)
		if k == "other" {
			continue
		}
		scores[k] += f.Size
		if scores[k] > scores[winner] || scores[k] == scores[winner] && k < winner {
			winner = k
		}
	}
	return winner
}
