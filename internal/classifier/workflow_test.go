package classifier

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"magnetharvester/internal/model"
)

func workflowEngine(t *testing.T, o Options) *Engine {
	t.Helper()
	e, err := New(o)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func TestUpstreamWorkflow(t *testing.T) {
	e := workflowEngine(t, Options{Workflow: "bitmagnet"})
	for _, tc := range []struct {
		name, kind     string
		size           uint64
		delete, enrich bool
	}{
		{"Stories.m4b", "audiobook", 51_000_000, false, false},
		{"Series.CBZ", "comic", 1, false, false},
		{"Notes.epub", "ebook", 12, false, false},
		{"Live.flac", "music", 500_000, false, false},
		{"Demo.exe", "software", 100, false, false},
		{"Sunrise.S03E07.1080p.HEVC.mkv", "tv_show", 120_000_000, false, true},
		{"New.Hope.2024.1080p.WEB-DL.mkv", "movie", 180_000_000, false, true},
		{"Never.Found.dat", "other", 22, false, false},
		{"XXX.mp4", "xxx", 2, false, false},
		{"preteen.txt", "other", 1, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := e.Evaluate(t.Context(), model.Torrent{Name: tc.name, FileCount: 1, TotalSize: tc.size})
			if err != nil || got.Media.ContentType != tc.kind || got.Delete != tc.delete || got.Enrich != tc.enrich {
				t.Fatalf("%+v %v", got, err)
			}
		})
	}
}

func TestGuideExamplesAndActionOrdering(t *testing.T) {
	f := rulesFile(t, `$schema: "https://bitmagnet.io/schemas/classifier-0.1.json"
workflow: custom
extensions:
  interesting_documents: [doc, docx, sample]
keywords:
  interesting_documents: ['annual reports?', 'year #+', '(red|blue) papers?']
actions:
  mark_interesting:
    if_else:
      condition:
        and:
          - "torrent.files.exists(f, f.extension in extensions.interesting_documents)"
          - "torrent.files.map(f, f.basePath).join(' ').matches(keywords.interesting_documents)"
          - not: "torrent.private"
      if_action:
        - add_tag: [interesting, reading]
        - set_content_type: ebook
workflows:
  custom:
    - run_workflow: default
    - run_action: mark_interesting
    - if_else:
        condition: {expression: "'interesting' in result.tags && result.contentType == contentType.ebook"}
        if_action: {add_tag: seen}
        else_action: {add_tag: ignored}
    - remove_tag: old
`)
	e := workflowEngine(t, Options{WorkflowFiles: []string{f}})
	in := model.Torrent{Name: "Docs", Files: []model.File{{Path: "Archive/Annual.REPORTS.SAMPLE", Size: 100}}, Tags: []string{"old", "reading"}}
	d, err := e.Evaluate(t.Context(), in)
	if err != nil || d.Media.ContentType != "ebook" || !slices.Equal(d.Tags, []string{"reading", "interesting", "seen"}) {
		t.Fatal(d, err)
	}
	if !slices.Equal(in.Tags, []string{"old", "reading"}) {
		t.Fatal("input mutated")
	}
	in.Private = true
	d, err = e.Evaluate(t.Context(), in)
	if err != nil || !slices.Equal(d.Tags, []string{"reading", "ignored"}) {
		t.Fatal(d, err)
	}
}

func TestFlagAndSourcePrecedence(t *testing.T) {
	first := rulesFile(t, `flag_definitions:
  allow: bool
  limit: int
  country: string
  names: string_list
  drop: content_type_list
flags:
  allow: false
  limit: 99
  country: us
  names: [one, two]
  drop: [comic, game]
extensions:
  ebook: [nov]
keywords:
  banned: ['sample priv*']
workflows:
  viewer: {add_tag: obsolete}
  main:
    - run_workflow: [default,viewer]
    - if_else:
        condition: "flags.allow && torrent.size > flags.limit && flags.country == 'uk' && 'two' in flags.names && !(result.contentType in flags.drop)"
        if_action: {add_tag: selected}
`)
	second := rulesFile(t, `workflow: viewer
flags: {allow: true, country: au}
workflows:
  viewer: {add_tag: current}
extensions: {ebook: [bbook]}
`)
	e := workflowEngine(t, Options{WorkflowFiles: []string{first, second}, Workflow: "main", Flags: map[string]any{"country": "uk"}, Extensions: map[string][]string{"ebook": {"webnovel"}}})
	for _, ext := range []string{"nov", "bbook", "webnovel", "epub"} {
		d, err := e.Evaluate(t.Context(), model.Torrent{Name: "Title." + ext, TotalSize: 120})
		if err != nil || d.Media.ContentType != "ebook" || !slices.Equal(d.Tags, []string{"current", "selected"}) {
			t.Fatal(ext, d, err)
		}
	}
	d, err := e.Evaluate(t.Context(), model.Torrent{Name: "sample.private.nov", TotalSize: 120})
	if err != nil || !d.Delete || len(d.Tags) != 0 {
		t.Fatal(d, err)
	}
	data, err := e.SourceYAML()
	if err != nil || !strings.Contains(string(data), "workflow: main") || strings.Contains(string(data), "obsolete") {
		t.Fatal(err)
	}
	if err := e.ValidateWorkflow("missing"); err == nil {
		t.Fatal("accepted unknown workflow")
	}
	d, err = e.EvaluateWith(t.Context(), model.Torrent{Name: "title"}, model.ReprocessOptions{ClassifierWorkflow: "viewer"})
	if err != nil || !slices.Equal(d.Tags, []string{"current"}) {
		t.Fatal(d, err)
	}
}

func TestFindMatchAndStop(t *testing.T) {
	e := workflowEngine(t, Options{Workflow: "match", RulesFile: rulesFile(t, `workflows:
  match:
    - find_match:
        - [{add_tag: rolled_back}, {set_content_type: ebook}, unmatched]
        - if_else:
            condition: "torrent.name == 'hit'"
            if_action: {add_tag: hit}
            else_action: unmatched
        - add_tag: fallback
    - find_match: [unmatched, unmatched]
    - add_tag: after
  miss: unmatched
  stop: [{add_tag: before}, delete, {add_tag: unreachable}]
`)})
	for _, name := range []string{"hit", "fallback"} {
		d, err := e.Evaluate(t.Context(), model.Torrent{Name: name})
		if err != nil || !slices.Equal(d.Tags, []string{name, "after"}) || d.Media.ContentType != "other" {
			t.Fatal(d, err)
		}
	}
	d, err := e.EvaluateWith(t.Context(), model.Torrent{}, model.ReprocessOptions{ClassifierWorkflow: "stop"})
	if err != nil || !d.Delete || !slices.Equal(d.Tags, []string{"before"}) {
		t.Fatal(d, err)
	}
	if _, err := e.EvaluateWith(t.Context(), model.Torrent{}, model.ReprocessOptions{ClassifierWorkflow: "miss"}); !errors.Is(err, errUnmatched) {
		t.Fatal(err)
	}
}

func TestTypedFieldsAndListOperators(t *testing.T) {
	f := rulesFile(t, `workflows:
  check:
    - run_workflow: default
    - if_else:
        condition:
          and:
            - "torrent.infoHash == 'abc' && torrent.filesCount == 2 && torrent.size == 3*mb"
            - "torrent.filesSize == 3*mb && torrent.files[0].fileType == fileType.video && torrent.files[1].fileType == fileType.subtitles"
            - "torrent.files.filter(f, f.extension == 'mkv').map(f, f.size).sum() == 2*mb"
            - "torrent.files.map(f, f.size).max() == 2*mb && torrent.files.map(f, f.size).min() == mb"
            - "torrent.files.map(f, f.index).isSorted() && torrent.fileExtensions.indexOf('mkv') == 0 && [1,2,2].lastIndexOf(2) == 2"
            - "torrent.files[0].baseName == 'Pilot' && torrent.files[0].basePath == 'Show/Pilot'"
            - "torrent.seeders == 5 && torrent.leechers == 2 && torrent.scope == 'public'"
            - "result.hasBaseTitle && result.contentType == contentType.tv_show && result.videoCodec == 'H.265' && result.videoResolution == '1080p' && result.episodes[0] == 'S02E03'"
        if_action: {add_tag: complete}
`)
	e := workflowEngine(t, Options{Workflow: "check", RulesFile: f})
	seeders, leechers := uint32(5), uint32(2)
	in := model.Torrent{Scope: "public", V1: "abc", Name: "Show.S02E03.1080p.x265", TotalSize: 3_000_000, Seeders: &seeders, Leechers: &leechers, Files: []model.File{{Path: "Show/Pilot.mkv", Size: 2_000_000}, {Path: "Show/Sub.srt", Size: 1_000_000}}}
	d, err := e.Evaluate(t.Context(), in)
	if err != nil || !slices.Equal(d.Tags, []string{"complete"}) {
		t.Fatal(d, err)
	}
}

func TestLocalMatchSchedulingAndPrivacy(t *testing.T) {
	calls := 0
	e := workflowEngine(t, Options{Lookup: func(ctx context.Context, scope string, m model.Media, byID bool) (model.Media, bool, error) {
		calls++
		if scope != "public" || !byID || m.TMDBID != 42 {
			t.Fatal(scope, m, byID)
		}
		return model.Media{Title: "Attached", TMDBID: 42, Overview: "from cache", Genres: []string{"Drama"}}, true, nil
	}})
	in := model.Torrent{Name: "Show.S02E03.1080p.x264.[tmdb-42].mkv", Scope: "public"}
	d, err := e.Evaluate(t.Context(), in)
	if err != nil || d.Enrich || d.Media.Title != "Attached" || d.Media.Episode != 3 || d.Media.Resolution != "1080p" || calls != 1 {
		t.Fatal(d, err, calls)
	}
	for _, tc := range []struct {
		scope                   string
		private, disabled, want bool
	}{{"public", false, false, true}, {"public", true, false, false}, {"i2p", false, false, false}, {"public", false, true, false}} {
		in.Scope, in.Private = tc.scope, tc.private
		d, err = e.EvaluateWith(t.Context(), in, model.ReprocessOptions{LocalSearchDisabled: true, APIsDisabled: tc.disabled})
		if err != nil || d.Enrich != tc.want || calls != 1 {
			t.Fatal(d, err, calls)
		}
	}
	in = model.Torrent{Name: "Dawn.2024.1080p.mkv", Media: model.Media{Title: "旧名", ContentType: "movie", TMDBID: 42, Overview: "cached"}}
	e = workflowEngine(t, Options{})
	d, err = e.Evaluate(t.Context(), in)
	if err != nil || d.Enrich || d.Media.TMDBID != 42 || d.Media.Overview != "cached" {
		t.Fatal(d, err)
	}
	d, err = e.EvaluateWith(t.Context(), in, model.ReprocessOptions{ClassifierRematch: true})
	if err != nil || !d.Enrich || d.Media.TMDBID != 0 || d.Media.Overview != "" {
		t.Fatal(d, err)
	}
}

func TestDeletionOptIn(t *testing.T) {
	for _, tc := range []struct {
		o    Options
		name string
		drop bool
	}{
		{Options{}, "preteen.txt", false},
		{Options{DeleteXXX: true}, "XXX.mp4", true},
		{Options{Flags: map[string]any{"delete_content_types": []string{"software"}}}, "install.exe", true},
		{Options{Workflow: "bitmagnet", Flags: map[string]any{"delete_content_types": []string{"software"}}}, "install.exe", true},
	} {
		e := workflowEngine(t, tc.o)
		d, err := e.Evaluate(t.Context(), model.Torrent{Name: tc.name, TotalSize: 100})
		if err != nil || d.Delete != tc.drop {
			t.Fatal(tc.name, d, err)
		}
	}
}

func TestReprocessFlagsCannotOverridePrivacy(t *testing.T) {
	e := workflowEngine(t, Options{RulesFile: rulesFile(t, `flag_definitions: {limit: int}
flags: {limit: 7, apis_enabled: false}
workflows:
  tagged:
    - run_workflow: default
    - if_else:
        condition: "flags.limit == 8 && flags.apis_enabled && !flags.local_search_enabled"
        if_action: {add_tag: requested}
`)})
	for _, bad := range []model.ReprocessOptions{
		{ClassifierWorkflow: "typo"},
		{ClassifierFlags: map[string]any{"typo": true}},
		{ClassifierFlags: map[string]any{"limit": 2.4}},
		{ClassifierFlags: map[string]any{"delete_xxx": "true"}},
		{ClassifierFlags: map[string]any{"delete_content_types": []any{"typo"}}},
	} {
		if err := e.ValidateReprocess(bad); err == nil {
			t.Fatalf("accepted %+v", bad)
		}
	}
	opts := model.ReprocessOptions{ClassifierWorkflow: "tagged", LocalSearchDisabled: true, ClassifierFlags: map[string]any{
		"apis_enabled": true, "tmdb_enabled": true, "local_search_enabled": true, "limit": float64(8),
	}}
	if err := e.ValidateReprocess(opts); err != nil {
		t.Fatal(err)
	}
	for _, in := range []model.Torrent{{Scope: "public"}, {Scope: "i2p"}, {Private: true}, {Blocked: true}, {Hidden: true}} {
		in.Name = "Example.2024.1080p.mkv"
		d, err := e.EvaluateWith(t.Context(), in, opts)
		want := in.Scope == "public"
		if err != nil || d.Enrich != want || slices.Contains(d.Tags, "requested") != want {
			t.Fatal(in, d, err)
		}
	}
	opts.APIsDisabled = true
	d, err := e.EvaluateWith(t.Context(), model.Torrent{Name: "Example.2024.1080p.mkv"}, opts)
	if err != nil || d.Enrich || len(d.Tags) > 0 {
		t.Fatal(d, err)
	}
	d, err = e.Evaluate(t.Context(), model.Torrent{Name: "Example.2024.1080p.mkv"})
	if err != nil || d.Enrich {
		t.Fatal(d, err)
	}
}

func TestSourceRoundTrip(t *testing.T) {
	e := workflowEngine(t, Options{RulesFile: rulesFile(t, "rules: [{name_regex: '^Test', genres: [], content_type: movie}]\n")})
	data, err := e.SourceYAML()
	if err != nil {
		t.Fatal(err)
	}
	copy := workflowEngine(t, Options{RulesFile: rulesFile(t, string(data))})
	for _, name := range []string{"Test.Anime.2024.1080p.ENG.mkv", "preteen.txt"} {
		in := model.Torrent{Name: name}
		want, err := e.Evaluate(t.Context(), in)
		if err != nil {
			t.Fatal(err)
		}
		got, err := copy.Evaluate(t.Context(), in)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Fatal(name, got, want, err)
		}
	}
}

func TestInvalidWorkflows(t *testing.T) {
	for _, src := range []string{
		"workflows: {x: {run_workflow: missing}}",
		"workflows: {x: {run_workflow: y}, y: {run_workflow: x}}",
		"actions: {a: {run_workflow: x}}\nworkflows: {x: {run_action: a}}",
		"workflows: {x: {if_else: {condition: 'torrent.unknown == true'}}}",
		"workflows: {x: {if_else: {condition: 'torrent.size + 1'}}}",
		"workflows: {x: {if_else: {condition: 'flags.typo'}}}",
		"workflows: {x: {if_else: {condition: 'exec(\"no\")'}}}",
		"workflows: {x: {if_else: {condition: true, typo: delete}}}",
		"workflows: {x: {shell: 'ignored'}}",
		"workflows: {x: {set_content_type: bad}}",
		"workflows: {x: {add_tag: ' '}}",
		"flag_definitions: {value: bool}",
		"flags: {typo: true}",
		"flags: {delete_content_types: [typo]}",
		"flags: {delete_xxx: 'yes'}",
		"flag_definitions: {delete_xxx: string}",
		"keywords: {bad: ['(']}",
		"keywords: {bad: ['Uppercase']}",
	} {
		if _, err := New(Options{RulesFile: rulesFile(t, src)}); err == nil {
			t.Errorf("accepted %s", src)
		}
	}
}

func TestBoundedWorkflow(t *testing.T) {
	var code strings.Builder
	code.WriteString("workflows:\n  step0: {add_tag: called}\n")
	for i := 1; i <= 13; i++ {
		fmt.Fprintf(&code, "  step%d: {run_workflow: [step%d, step%d]}\n", i, i-1, i-1)
	}
	e := workflowEngine(t, Options{RulesFile: rulesFile(t, code.String()), Workflow: "step13"})
	if d, err := e.Evaluate(t.Context(), model.Torrent{}); err == nil || len(d.Tags) > 0 {
		t.Fatal(d, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := e.Evaluate(ctx, model.Torrent{}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestConcurrentWorkflowIsolation(t *testing.T) {
	e := workflowEngine(t, Options{Workflow: "bitmagnet"})
	in := model.Torrent{Name: "Film.2024.1080p.mkv", TotalSize: 123_000_000, Tags: []string{"a"}}
	var wg sync.WaitGroup
	for i := range 20 {
		wg.Go(func() {
			d, err := e.EvaluateWith(t.Context(), in, model.ReprocessOptions{APIsDisabled: i%2 == 0})
			if err != nil || d.Enrich != (i%2 != 0) || !reflect.DeepEqual(d.Tags, []string{"a"}) {
				t.Error(d, err)
				return
			}
			d.Tags[0] = "changed"
		})
	}
	wg.Wait()
	if in.Tags[0] != "a" {
		t.Fatal("tag alias")
	}
}
