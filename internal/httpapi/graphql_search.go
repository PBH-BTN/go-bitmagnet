package httpapi

import (
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"

	gql "github.com/graphql-go/graphql"
	"magnetharvester/internal/model"
)

type gqlFacet struct {
	name, key string
	kind      gql.Type
}

var gqlFacets = []gqlFacet{
	{"contentType", "content_type", contentType}, {"torrentSource", "source", gql.String}, {"torrentTag", "tag", gql.String},
	{"torrentFileType", "category", fileType}, {"genre", "genre", gql.String}, {"releaseYear", "year", yearType},
	{"language", "language", gqlEnum("Language", "af ar az be bg bs ca ce co cs cy da de el en es et eu fa fi fr he hi hr hu hy id is it ja ka ko ku lt lv mi mk ml mn ms mt nl no pl pt ro ru sa sk sl sm so sr sv ta te th tr uk vi yi zh zu")},
	{"videoResolution", "resolution", gqlEnum("VideoResolution", "V360p V480p V540p V576p V720p V1080p V1440p V2160p V4320p V360i V480i V540i V576i V720i V1080i V1440i V2160i V4320i")},
	{"videoSource", "video_source", gqlEnum("VideoSource", "CAM TELESYNC TELECINE WORKPRINT DVD TV WEBDL WEBRip BluRay WEB HDTV DVDRip BDRip BRRip DVDSCR DVD5 DVD9 HDCAM HDTS CAMRIP REMUX")},
	{"videoCodec", "codec", gqlEnum("VideoCodec", "H264 H265 x264 x265 XviD DivX MPEG2 MPEG4 AV1 VP8 VP9")},
}

func gqlOrderInput(prefix, fields string) *gql.List {
	order := gqlInput(prefix+"OrderByInput", gql.InputObjectConfigFieldMap{
		"field": {Type: gql.NewNonNull(gqlEnum(prefix+"OrderByField", fields))}, "descending": {Type: gql.Boolean},
	})
	return gql.NewList(gql.NewNonNull(order))
}

func gqlPageFields() gql.InputObjectConfigFieldMap {
	return gql.InputObjectConfigFieldMap{
		"scope": {Type: gql.String}, "limit": {Type: gql.Int}, "offset": {Type: gql.Int}, "page": {Type: gql.Int},
		"totalCount": {Type: gql.Boolean}, "hasNextPage": {Type: gql.Boolean}, "cached": {Type: gql.Boolean},
		"infoHashes": {Type: gql.NewList(gql.NewNonNull(hashType))},
	}
}

func (a api) contentQuery(file *gql.Object) *gql.Object {
	logic := gqlEnum("FacetLogic", "and or")
	inputs, aggs := gql.InputObjectConfigFieldMap{}, gql.Fields{}
	for _, f := range gqlFacets {
		base := strings.ToUpper(f.name[:1]) + f.name[1:]
		filter := f.kind
		switch f.key {
		case "source", "tag", "language", "genre", "category":
			filter = gql.NewNonNull(filter)
		}
		spec := gql.InputObjectConfigFieldMap{"aggregate": {Type: gql.Boolean}, "filter": {Type: gql.NewList(filter)}}
		switch f.key {
		case "tag", "source", "genre", "category":
			spec["logic"] = &gql.InputObjectFieldConfig{Type: logic}
		}
		inputs[f.name] = &gql.InputObjectFieldConfig{Type: gqlInput(base+"FacetInput", spec)}
		aggs[f.name] = &gql.Field{Type: gql.NewList(gqlObject(base+"Agg", gql.Fields{
			"value": {Type: f.kind}, "label": {Type: gql.String}, "count": {Type: gql.Int}, "isEstimate": {Type: gql.Boolean},
		}))}
	}
	fields := gqlPageFields()
	for _, k := range []string{"queryString", "sort", "category"} {
		fields[k] = &gql.InputObjectFieldConfig{Type: gql.String}
	}
	fields["aggregationBudget"] = &gql.InputObjectFieldConfig{Type: gql.Float}
	fields["facets"] = &gql.InputObjectFieldConfig{Type: gqlInput("TorrentContentFacetsInput", inputs)}
	fields["orderBy"] = &gql.InputObjectFieldConfig{Type: gqlOrderInput("TorrentContent", "relevance published_at updated_at size files_count seeders leechers name info_hash")}
	input := gqlInput("TorrentContentSearchQueryInput", fields)
	result := gqlObject("TorrentContentSearchResult", gql.Fields{
		"items": {Type: gql.NewList(gqlItemSchema(file))}, "hasNextPage": {Type: gql.Boolean},
		"totalCount": {Type: gql.Int}, "totalCountIsEstimate": {Type: gql.Boolean},
		"aggregations": {Type: gqlObject("TorrentContentAggregations", aggs)},
	})
	return gqlObject("TorrentContentQuery", gql.Fields{
		"search": {Type: result, Args: gql.FieldConfigArgument{"input": {Type: input}}, Resolve: a.resolveSearch},
	})
}

func gqlFacetValue(key, raw string) any {
	if raw == "" {
		return nil
	}
	switch key {
	case "resolution":
		return "V" + raw
	case "video_source":
		if raw == "WEB-DL" {
			return "WEBDL"
		}
	case "category":
		return gqlFileType(raw)
	case "year":
		n, _ := strconv.Atoi(raw)
		return n
	case "codec":
		switch raw {
		case "H.264":
			return "H264"
		case "H.265":
			return "x265"
		case "XVID":
			return "XviD"
		case "DIVX":
			return "DivX"
		}
	}
	return raw
}

func gqlFilterValue(key, value string) string {
	switch key {
	case "category":
		switch value {
		case "document":
			return "book"
		case "data":
			return "other"
		}
	case "resolution":
		return strings.TrimPrefix(value, "V")
	case "video_source":
		if value == "WEBDL" {
			return "WEB-DL"
		}
	case "codec":
		switch value {
		case "x264", "H264":
			return "H.264"
		case "x265", "H265":
			return "H.265"
		case "XviD", "DivX":
			return strings.ToUpper(value)
		}
	}
	return value
}

func gqlList(v any) []string {
	values, _ := v.([]any)
	out := make([]string, len(values))
	for i, v := range values {
		if v != nil {
			out[i] = fmt.Sprint(v)
		}
	}
	return out
}

func gqlPage(input gqlMap) (model.Search, error) {
	args := url.Values{}
	for _, key := range []string{"scope", "limit", "offset", "category", "sort", "queryString"} {
		if v := input[key]; v != nil {
			if key == "queryString" {
				key = "q"
			}
			args.Set(key, fmt.Sprint(v))
		}
	}
	p, err := searchArgs(args)
	if err != nil {
		return p, err
	}
	if page, ok := input["page"].(int); ok {
		if page < 1 || page > 1+(100000-p.Offset)/p.Limit {
			return p, errors.New("invalid page")
		}
		p.Offset += (page - 1) * p.Limit
	}
	if input["infoHashes"] != nil {
		p.Hashes = gqlList(input["infoHashes"])
		if len(p.Hashes) == 0 || len(p.Hashes) > 100 {
			return p, errors.New("expected 1 to 100 info hashes")
		}
		for _, v := range p.Hashes {
			if !validHash(v) {
				return p, errors.New("invalid hash")
			}
		}
	}
	return p, nil
}

func gqlOrder(input gqlMap) (string, bool, error) {
	order, _ := input["orderBy"].([]any)
	if len(order) == 0 {
		return "", false, nil
	}
	if len(order) > 1 {
		return "", false, errors.New("only one orderBy field is supported")
	}
	first, _ := order[0].(gqlMap)
	field, _ := first["field"].(string)
	desc, ok := first["descending"].(bool)
	if !ok {
		desc = field != "name" && field != "info_hash" && field != "index" && field != "path" && field != "extension"
	}
	return field, desc, nil
}
func applyGQLFilters(p *model.Search, input gqlMap) error {
	key, descending, err := gqlOrder(input)
	if err != nil {
		return err
	}
	if key != "" {
		order := map[string][2]string{
			"relevance": {"latest", "latest"}, "published_at": {"oldest", "published"}, "updated_at": {"updated_asc", "latest"},
			"size": {"size_asc", "size_desc"}, "files_count": {"files_asc", "files_desc"}, "seeders": {"seeders_asc", "seeders"},
			"leechers": {"leechers_asc", "leechers"}, "name": {"name", "name_desc"}, "info_hash": {"id", "id_desc"},
		}[key]
		p.Sort = order[0]
		if descending {
			p.Sort = order[1]
		}
	}
	facets, _ := input["facets"].(gqlMap)
	args := url.Values{}
	if p.Category != "" {
		args.Set("category", p.Category)
	}
	for _, f := range gqlFacets {
		spec, _ := facets[f.name].(gqlMap)
		vals := gqlList(spec["filter"])
		if len(vals) == 0 {
			continue
		}
		if len(vals) > 64 {
			return errors.New("too many facet values")
		}
		and := spec["logic"] == "and"
		switch f.key {
		case "content_type":
			if slices.Contains(vals, "") {
				p.ContentTypes = vals
				continue
			}
		case "tag":
			p.TagAll = and
		case "source":
			p.SourceAll = and
		case "genre":
			p.GenreAll = and
		case "category":
			if p.Category != "" || and && len(vals) > 1 {
				return errors.New("only one primary file category is indexed")
			}
		}
		for _, v := range vals {
			if v == "" || strings.Contains(v, ",") {
				return errors.New("invalid facet value")
			}
			if f.key == "year" {
				year, err := strconv.Atoi(v)
				if err != nil || year <= 0 || year > 9999 {
					return errors.New("invalid release year")
				}
				if len(vals) > 1 {
					p.Years = append(p.Years, year)
					continue
				}
			}
			args.Add(f.key, gqlFilterValue(f.key, v))
		}
	}
	return advancedArgs(args, p)
}

func (a api) resolveSearch(r gql.ResolveParams) (any, error) {
	input, _ := r.Args["input"].(gqlMap)
	p, err := gqlPage(input)
	if err != nil {
		return nil, err
	}
	if err = applyGQLFilters(&p, input); err != nil {
		return nil, err
	}
	fields := selectedFields(r.Info)
	p.Facets = fields["totalCount"] || fields["aggregations"]
	p.IncludeFiles = fields["files"]
	res, err := a.gqlRead(r.Context, p)
	if err != nil {
		return nil, errors.New("index unavailable")
	}
	items := make([]gqlMap, 0, len(res.Items))
	nfiles := 0
	if fields["items"] {
		for i := range res.Items {
			if t := &res.Items[i]; t.Scope != p.Scope || t.Hidden || t.Blocked {
				continue
			}
			if p.IncludeFiles {
				nfiles += len(res.Items[i].Files)
				if nfiles > 10000 {
					return nil, errors.New("too many files, use torrent.files or reduce limit")
				}
			}
			items = append(items, gqlCatalogItem(&res.Items[i], p.IncludeFiles))
		}
	}
	aggs := gqlMap{}
	for _, f := range gqlFacets {
		buckets := []gqlMap{}
		for _, b := range res.Facets[f.key] {
			buckets = append(buckets, gqlMap{"value": gqlFacetValue(f.key, b.Value), "label": b.Value, "count": b.Count, "isEstimate": false})
		}
		aggs[f.name] = buckets
	}
	return gqlMap{"items": items, "hasNextPage": res.HasMore, "totalCount": res.Total, "totalCountIsEstimate": false, "aggregations": aggs}, nil
}
