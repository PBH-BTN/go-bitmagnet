package classifier

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"magnetharvester/internal/model"
)

func TestReleaseNames(t *testing.T) {
	e, err := New(Options{})
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name string
		want model.Media
	}{
		{"Into.the.Fog.2024.1080p.BluRay.x264.ENG.CHS-GRP.mkv", model.Media{Title: "Into the Fog", ContentType: "movie", Year: 2024, Resolution: "1080p", Codec: "H.264", VideoSource: "BluRay", Languages: []string{"en", "zh"}, ReleaseGroup: "GRP"}},
		{"My.Show.S02E03.2160p.WEB-DL.H.265.DDP5.1-TEAM", model.Media{Title: "My Show", ContentType: "tv_show", Season: 2, Episode: 3, Resolution: "2160p", Codec: "H.265", VideoSource: "WEB-DL", ReleaseGroup: "TEAM"}},
		{"【字幕组】风起 第二季 第十二集 [日语中字][1080P][HEVC].mp4", model.Media{Title: "风起", ContentType: "tv_show", Season: 2, Episode: 12, Resolution: "1080p", Codec: "H.265", Genres: []string{"Animation"}, ReleaseGroup: "字幕组", Languages: []string{"ja", "zh"}}},
		{"[SubsPlease] Star Road - 03 (1920x1080) [DEADBEEF].mkv", model.Media{Title: "Star Road", ContentType: "tv_show", Episode: 3, Resolution: "1080p", ReleaseGroup: "SubsPlease", Genres: []string{"Animation"}}},
		{"Dawn.1x08.720p.HDTV.AVC", model.Media{Title: "Dawn", ContentType: "tv_show", Season: 1, Episode: 8, Resolution: "720p", VideoSource: "HDTV", Codec: "H.264"}},
		{"1917.2019.4K.WEBRip.AV1", model.Media{Title: "1917", ContentType: "movie", Year: 2019, Resolution: "2160p", VideoSource: "WEBRip", Codec: "AV1"}},
		{"Discovery (2022) {imdb-tt1234567} [tmdb-5678].mkv", model.Media{Title: "Discovery", ContentType: "movie", Year: 2022, IMDBID: "tt1234567", TMDBID: 5678}},
		{"Daily Report.2023.04.21.1080i.WEB-DL", model.Media{Title: "Daily Report", Year: 2023, ContentType: "tv_show", Resolution: "1080i", VideoSource: "WEB-DL"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := e.Classify(model.Torrent{Name: tt.name})
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("got %+v\nwant %+v", got, tt.want)
			}
		})
	}
}

func TestFileEvidence(t *testing.T) {
	e := &Engine{}
	for _, tt := range []struct{ name, file, kind string }{
		{"Album", "side A/track 1.flac", "music"},
		{"Stories", "part-1.M4B", "audiobook"},
		{"有声书集", "chapter 1.mp3", "audiobook"},
		{"History", "books/volume 1.epub", "ebook"},
		{"Manga Collection", "issue 1.pdf", "comic"},
		{"Stars", "issue 1.cbz", "comic"},
		{"Switch", "version.nsp", "game"},
		{"Demo-GOG", "setup.exe", "game"},
		{"Installer", "linux.deb", "software"},
		{"West", "movie.m2ts", "movie"},
		{"South", "XXX/clip.mp4", "xxx"},
		{"Archive", "chapter.log", "other"},
		{"Public archive", "Chapter.S03E04.mkv", "tv_show"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got := e.Classify(model.Torrent{Name: tt.name, Files: []model.File{{Path: tt.file, Size: 9000}, {Path: "notice.nfo", Size: 100}}})
			if got.ContentType != tt.kind {
				t.Errorf("want %q, got %+v", tt.kind, got)
			}
		})
	}
	got := e.Classify(model.Torrent{Name: "Show.S03.Complete", Category: "video", Files: []model.File{
		{Path: "pilot.S03E02.720p.mkv", Size: 300}, {Path: "episode.S03E01.1080p.mkv", Size: 700}, {Path: "OST.flac", Size: 50},
	}})
	if got.Episode != 0 || got.Season != 3 || got.Resolution != "1080p" || got.ContentType != "tv_show" {
		t.Errorf("pack inherited individual episode: %+v", got)
	}
	got = e.Classify(model.Torrent{Name: "Truncated", Category: "video", TotalSize: 12000, FileCount: 2, Files: []model.File{{Path: "guide.pdf", Size: 42}}})
	if got.ContentType != "movie" {
		t.Errorf("lost original category: %+v", got)
	}
}

func rulesFile(t *testing.T, contents string) string {
	t.Helper()
	name := filepath.Join(t.TempDir(), "rules.yml")
	if err := os.WriteFile(name, []byte(contents), 0600); err != nil {
		t.Fatal(err)
	}
	return name
}

func TestRules(t *testing.T) {
	e, err := New(Options{RulesFile: rulesFile(t, `rules:
  - name_regex: '^Vault - (.+)$'
    category: video
    file_regex: '(?i)\.mkv$'
    min_size: 200
    max_size: 250
    content_type: tv_show
    title: '${1}'
    languages: [zh, ja]
    genres: [Animation]
    year: 2024
    tmdb_id: 42
    imdb_id: tt1234567
  - name_regex: '^Vault'
    content_type: other
`)})
	if err != nil {
		t.Fatal(err)
	}
	in := model.Torrent{Name: "Vault - Dawn", Category: "video", TotalSize: 200, Files: []model.File{{Path: "a.mkv"}}}
	got := e.Classify(in)
	want := model.Media{Title: "Dawn", ContentType: "tv_show", Languages: []string{"zh", "ja"}, Genres: []string{"Animation"}, Year: 2024, TMDBID: 42, IMDBID: "tt1234567"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
	got.Languages[0] = "fr"
	if e.Classify(in).Languages[0] != "zh" {
		t.Error("mutable rule result")
	}
	in.TotalSize = 251
	if e.Classify(in).ContentType != "other" {
		t.Error("max_size did not apply")
	}
	in.TotalSize = 220
	in.Files = nil
	if e.Classify(in).ContentType != "other" {
		t.Error("file condition did not apply")
	}
}

func TestInvalidRules(t *testing.T) {
	for _, src := range []string{
		"rules: [{name_regex: '[', content_type: music}]",
		"rules: [{name_regex: 'a', content_type: bad}]",
		"rules: [{content_type: music}]",
		"rules: [{name_regex: 'a', languges: [zh]}]",
		"rules: [{category: book, languages: [invalid]}]",
		"rules: [{category: book, min_size: 200, max_size: 1}]",
		"rules: [{category: book}]",
		"rules: []\n---\nrules: []",
		strings.Repeat("!", 1<<20+1),
	} {
		if _, err := New(Options{RulesFile: rulesFile(t, src)}); err == nil {
			t.Error("accepted invalid rule")
		}
	}
}

func TestLocalOnlyByDefault(t *testing.T) {
	e, err := New(Options{Client: &http.Client{Transport: mock(func(*http.Request) (*http.Response, error) { t.Fatal("unexpected network request"); return nil, nil })}})
	if err != nil {
		t.Fatal(err)
	}
	m := e.Classify(model.Torrent{Name: "Sunrise.2024.1080p.mkv"})
	got, err := e.Enrich(context.Background(), m)
	if err != nil || !reflect.DeepEqual(m, got) {
		t.Fatal(got, err)
	}
}

func FuzzClassify(f *testing.F) {
	f.Add("Sunrise.S04E03.mkv")
	f.Add("[组] 示例 第一季 [720P]")
	f.Add("")
	e := &Engine{}
	f.Fuzz(func(t *testing.T, s string) {
		if len(s) > 4096 {
			t.Skip()
		}
		m := e.Classify(model.Torrent{Name: s})
		if !model.ValidContentType(m.ContentType) {
			t.Fatalf("bad class %+v", m)
		}
	})
}
