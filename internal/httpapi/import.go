package httpapi

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"strings"

	"magnetharvester/internal/model"
)

const (
	maxUpload     = 64 << 20
	maxTorrent    = 32 << 20
	maxLine       = 1 << 20
	maxGroupRows  = 256
	maxGroupBytes = 2 << 20
)

// batchImporter commits all rows or none. Non-capacity failures may be
// retried individually to attribute validation errors to their input lines.
type batchImporter interface {
	ImportBatch(context.Context, []model.Import) error
}

func attachImportID(m *model.Import, id string) {
	if id == "" {
		return
	}
	if m.Hint == nil {
		m.Hint = &model.Hint{}
	}
	m.Hint.ImportID = id
}

type rejection struct {
	Line  int    `json:"line"`
	Error string `json:"error"`
}

type receipt struct {
	Accepted   int         `json:"accepted"`
	Rejected   int         `json:"rejected"`
	Errors     []rejection `json:"errors,omitempty"`
	Error      string      `json:"error,omitempty"`
	ResumeLine int         `json:"resume_line,omitempty"`
}

func (v *receipt) reject(line int, reason string) {
	v.Rejected++
	if len(v.Errors) < 20 {
		v.Errors = append(v.Errors, rejection{line, reason})
	}
}

func lineImport(raw []byte, scope string) (model.Import, error) {
	m := model.Import{Scope: scope, Source: "import"}
	if bytes.HasPrefix(raw, []byte("magnet:?")) {
		m.Magnet = string(raw)
		return m, nil
	}
	var item struct {
		model.Hint
		Scope      string `json:"scope"`
		InfoHash   string `json:"infoHash"`
		InfoHashV2 string `json:"infoHashV2"`
		Hash       string `json:"hash"`
		Name       string `json:"name"`
		Magnet     string `json:"magnet"`
		Size       uint64 `json:"size"`
		Source     string `json:"source"`
		Private    bool   `json:"private"`
	}
	if err := json.Unmarshal(raw, &item); err != nil {
		return m, errors.New("需提供磁力链接或单行 JSON 记录")
	}
	if item.Scope != "" && item.Scope != scope {
		return m, errors.New("导入记录的网络与目标网络不一致")
	}
	if len(item.Name) > 4096 || len(item.Source) > 128 || strings.ContainsRune(item.Source, 0) {
		return m, errors.New("名称或来源无效")
	}
	m.Name, m.TotalSize, m.Private = item.Name, item.Size, item.Private
	m.HashV2 = strings.ToLower(item.InfoHashV2)
	if m.HashV2 != "" && (len(m.HashV2) != 64 || !validHash(m.HashV2)) {
		return m, errors.New("无效的 v2 哈希")
	}
	if item.Hint.HasValues() {
		if data, err := json.Marshal(item.Hint); err != nil || len(data) > 16384 || len(item.ImportID) > 128 {
			return m, errors.New("导入提示过长")
		}
		m.Hint = &item.Hint
	}
	if item.Source != "" {
		m.Source = item.Source
	}
	if item.Magnet != "" {
		if !strings.HasPrefix(item.Magnet, "magnet:?") {
			return m, errors.New("磁力链接格式错误")
		}
		m.Magnet = item.Magnet
	} else {
		if item.InfoHash == "" {
			item.InfoHash = item.Hash
		}
		m.Hash = strings.TrimPrefix(strings.ToLower(item.InfoHash), "0x")
		if !validHash(m.Hash) {
			return m, errors.New("infoHash 应为 40 或 64 位十六进制字符串")
		}
	}
	return m, nil
}

// upload accepts raw metainfo or a stream of magnet links / bitmagnet JSON
// objects. Each line is acknowledged independently, including on backpressure.
func (a api) upload(w http.ResponseWriter, r *http.Request) {
	scope, err := readScope(r.URL.Query().Get("scope"))
	if err != nil {
		problem(w, 400, err.Error())
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxUpload)
	importID := strings.TrimSpace(r.Header.Get("X-Import-Id"))
	if len(importID) > 128 {
		problem(w, 400, "导入批号过长")
		return
	}
	media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	index := r.URL.Query().Get("index")
	if index != "" && index != "true" && index != "false" {
		problem(w, 400, "index 应为 true 或 false")
		return
	}
	direct := index == "true" || index == "" && r.URL.Path == "/import" && media == "application/json" && a.backend.Stats().Mode == "full"
	if direct && a.backend.Stats().Mode == "basic" {
		problem(w, 400, "基本模式不支持直接收录 JSON")
		return
	}
	var input io.Reader = r.Body
	if media == "multipart/form-data" {
		mr, err := r.MultipartReader()
		if err != nil {
			problem(w, 400, "无效的 multipart 请求")
			return
		}
		part, err := mr.NextPart()
		if err != nil || part.FileName() == "" {
			problem(w, 400, "首个表单字段须为文件")
			return
		}
		media, _, _ = mime.ParseMediaType(part.Header.Get("Content-Type"))
		if strings.HasSuffix(strings.ToLower(part.FileName()), ".torrent") {
			media = "application/x-bittorrent"
		}
		input = part
	}
	reader := bufio.NewReader(input)
	head, _ := reader.Peek(1)
	var result receipt
	backpressure := func(line int) bool {
		result.Error = "队列已满，请稍后从指定行继续"
		result.ResumeLine = line
		w.Header().Set("Retry-After", "5")
		respond(w, 503, result)
		return false
	}
	commit := func(m model.Import, line int) bool {
		err := a.backend.Import(r.Context(), m)
		if errors.Is(err, model.ErrBusy) {
			return backpressure(line)
		}
		if err != nil {
			result.reject(line, "未能接收此项，请检查格式、哈希及采集配置")
		} else {
			result.Accepted++
		}
		return true
	}
	if media == "application/x-bittorrent" || bytes.Equal(head, []byte{'d'}) {
		buf, err := io.ReadAll(io.LimitReader(reader, maxTorrent+1))
		if len(buf) > maxTorrent {
			problem(w, 413, "种子文件不能超过 32 MiB")
			return
		}
		if err != nil || len(buf) == 0 {
			problem(w, 400, "无法读取种子文件")
			return
		}
		if !commit(model.Import{Scope: scope, Torrent: buf, Source: "import"}, 1) {
			return
		}
	} else {
		sc := bufio.NewScanner(reader)
		sc.Buffer(make([]byte, 4096), maxLine)
		batch, supportsBatch := a.backend.(batchImporter)
		var rows []model.Import
		var positions []int
		groupBytes := 0
		flush := func() bool {
			if len(rows) == 0 {
				return true
			}
			err := batch.ImportBatch(r.Context(), rows)
			switch {
			case err == nil:
				result.Accepted += len(rows)
			case errors.Is(err, model.ErrBusy):
				return backpressure(positions[0])
			default:
				for i, m := range rows {
					if !commit(m, positions[i]) {
						return false
					}
				}
			}
			clear(rows)
			rows, positions, groupBytes = rows[:0], positions[:0], 0
			return true
		}
		line := 0
		for sc.Scan() {
			line++
			raw := bytes.TrimSpace(sc.Bytes())
			if len(raw) == 0 {
				continue
			}
			m, err := lineImport(raw, scope)
			if err != nil {
				// Do not count a rejected line beyond a possible resume point.
				if !flush() {
					return
				}
				result.reject(line, err.Error())
				continue
			}
			attachImportID(&m, importID)
			m.Index = direct && m.Magnet == ""
			if !supportsBatch {
				if !commit(m, line) {
					return
				}
				continue
			}
			if groupBytes+len(sc.Bytes()) > maxGroupBytes && !flush() {
				return
			}
			rows = append(rows, m)
			positions = append(positions, line)
			groupBytes += len(sc.Bytes())
			if (len(rows) == maxGroupRows || groupBytes == maxGroupBytes) && !flush() {
				return
			}
		}
		if !flush() {
			return
		}
		if sc.Err() != nil {
			result.Error = "读取中断，请检查每行不超过 1 MiB、请求不超过 64 MiB"
			result.ResumeLine = line + 1
			respond(w, 413, result)
			return
		}
	}
	switch {
	case result.Accepted == 0 && result.Rejected == 0:
		problem(w, 400, "导入内容为空")
	case result.Accepted == 0:
		result.Error = "没有可接收的记录"
		respond(w, 422, result)
	case result.Rejected > 0:
		respond(w, 207, result)
	default:
		respond(w, 202, result)
	}
}
