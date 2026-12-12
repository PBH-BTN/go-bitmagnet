package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sync/atomic"
	"time"

	gql "github.com/graphql-go/graphql"
)

// The read-only subset shares search validation and pagination with REST.
// Represent file sizes as decimal strings to preserve the full UInt64 range.
type gqlBudget struct{}

func (a api) graphql() http.HandlerFunc {
	input := gql.NewInputObject(gql.InputObjectConfig{Name: "TorrentContentSearchQueryInput", Fields: gql.InputObjectConfigFieldMap{
		"scope": {Type: gql.String}, "queryString": {Type: gql.String}, "category": {Type: gql.String},
		"sort": {Type: gql.String}, "limit": {Type: gql.Int}, "offset": {Type: gql.Int},
	}})
	torrent := gql.NewObject(gql.ObjectConfig{Name: "Torrent", Fields: gql.Fields{
		"id": {Type: gql.String}, "name": {Type: gql.String}, "scope": {Type: gql.String},
		"size": {Type: gql.String}, "filesCount": {Type: gql.Int}, "private": {Type: gql.Boolean},
		"infoHash": {Type: gql.String}, "infoHashV2": {Type: gql.String},
	}})
	item := gql.NewObject(gql.ObjectConfig{Name: "TorrentContent", Fields: gql.Fields{
		"id": {Type: gql.String}, "title": {Type: gql.String}, "contentType": {Type: gql.String},
		"infoHash": {Type: gql.String}, "torrent": {Type: torrent},
	}})
	result := gql.NewObject(gql.ObjectConfig{Name: "TorrentContentSearchResult", Fields: gql.Fields{
		"items": {Type: gql.NewList(item)}, "hasNextPage": {Type: gql.Boolean},
	}})
	content := gql.NewObject(gql.ObjectConfig{Name: "TorrentContentQuery", Fields: gql.Fields{
		"search": {Type: result, Args: gql.FieldConfigArgument{"input": {Type: input}}, Resolve: a.resolveSearch},
	}})
	schema, err := gql.NewSchema(gql.SchemaConfig{Query: gql.NewObject(gql.ObjectConfig{Name: "Query", Fields: gql.Fields{
		"torrentContent": {Type: content, Resolve: func(p gql.ResolveParams) (any, error) { return true, nil }},
	}})})
	if err != nil {
		panic(err)
	}
	return func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Query         string
			Variables     map[string]any
			OperationName string
		}
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 16384)).Decode(&body) != nil || body.Query == "" {
			problem(w, 400, "需要包含 query 的 JSON 请求")
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()
		ctx = context.WithValue(ctx, gqlBudget{}, new(atomic.Bool))
		res := gql.Do(gql.Params{Context: ctx, Schema: schema, RequestString: body.Query, VariableValues: body.Variables, OperationName: body.OperationName})
		respond(w, 200, res)
	}
}

func (a api) resolveSearch(p gql.ResolveParams) (any, error) {
	if p.Context.Value(gqlBudget{}).(*atomic.Bool).Swap(true) {
		return nil, errors.New("one search per request")
	}
	args := url.Values{}
	input, _ := p.Args["input"].(map[string]any)
	for k, v := range input {
		if v == nil {
			continue
		}
		if k == "queryString" {
			k = "q"
		}
		args.Set(k, fmt.Sprint(v))
	}
	params, err := searchArgs(args)
	if err != nil {
		return nil, err
	}
	res, err := a.backend.Search(p.Context, params)
	if err != nil {
		return nil, errors.New("index unavailable")
	}
	items := make([]map[string]any, 0, len(res.Items))
	for _, t := range res.Items {
		items = append(items, map[string]any{
			"id": t.ID, "title": t.Name, "contentType": t.Category, "infoHash": t.V1,
			"torrent": map[string]any{"id": t.ID, "name": t.Name, "size": fmt.Sprint(t.TotalSize),
				"scope": t.Scope, "infoHash": t.V1, "infoHashV2": t.V2, "filesCount": t.FileCount, "private": t.Private},
		})
	}
	return map[string]any{"items": items, "hasNextPage": res.HasMore}, nil
}
