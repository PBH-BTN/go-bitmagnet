package httpapi

import (
	"cmp"
	"errors"
	"path"
	"slices"
	"strings"

	gql "github.com/graphql-go/graphql"
	"magnetharvester/internal/model"
)

func (a api) torrentQuery(file *gql.Object) *gql.Object {
	fields := gqlPageFields()
	fields["orderBy"] = &gql.InputObjectFieldConfig{Type: gqlOrderInput("TorrentFiles", "index path extension size")}
	filesInput := gqlInput("TorrentFilesQueryInput", fields)
	files := gqlObject("TorrentFilesQueryResult", gql.Fields{
		"items": {Type: gql.NewList(file)}, "totalCount": {Type: gql.Int}, "hasNextPage": {Type: gql.Boolean},
	})
	source := gqlObject("TorrentSource", gqlFields(gql.Fields{}, gql.String, "key name"))
	sources := gqlObject("TorrentListSourcesResult", gql.Fields{"sources": {Type: gql.NewList(source)}})
	suggestInput := gqlInput("SuggestTagsQueryInput", gql.InputObjectConfigFieldMap{
		"scope": {Type: gql.String}, "prefix": {Type: gql.String}, "exclusions": {Type: gql.NewList(gql.NewNonNull(gql.String))},
	})
	tag := gqlObject("SuggestedTag", gql.Fields{"name": {Type: gql.String}, "count": {Type: gql.Int}})
	suggestions := gqlObject("TorrentSuggestTagsResult", gql.Fields{"suggestions": {Type: gql.NewList(tag)}})
	return gqlObject("TorrentQuery", gql.Fields{
		"files":       {Type: files, Args: gql.FieldConfigArgument{"input": {Type: gql.NewNonNull(filesInput)}}, Resolve: a.resolveFiles},
		"listSources": {Type: sources, Args: gql.FieldConfigArgument{"scope": {Type: gql.String}}, Resolve: a.resolveSuggestions},
		"suggestTags": {Type: suggestions, Args: gql.FieldConfigArgument{"input": {Type: suggestInput}}, Resolve: a.resolveSuggestions},
	})
}

func (a api) resolveSuggestions(r gql.ResolveParams) (any, error) {
	args := r.Args
	if r.Info.FieldName == "suggestTags" {
		args, _ = r.Args["input"].(gqlMap)
	}
	scope, _ := args["scope"].(string)
	scope, err := readScope(scope)
	if err != nil {
		return nil, err
	}
	res, err := a.gqlRead(r.Context, model.Search{Scope: scope, Limit: 1, Facets: true})
	if err != nil {
		return nil, errors.New("index unavailable")
	}
	list := []gqlMap{}
	if r.Info.FieldName == "listSources" {
		for _, b := range res.Facets["source"] {
			list = append(list, gqlMap{"key": b.Value, "name": b.Value})
		}
		return gqlMap{"sources": list}, nil
	}
	prefix, _ := args["prefix"].(string)
	prefix = strings.ToLower(prefix)
	exclusions := gqlList(args["exclusions"])
	for _, b := range res.Facets["tag"] {
		if strings.HasPrefix(strings.ToLower(b.Value), prefix) && !slices.Contains(exclusions, b.Value) {
			list = append(list, gqlMap{"name": b.Value, "count": b.Count})
		}
	}
	return gqlMap{"suggestions": list}, nil
}

func (a api) resolveFiles(r gql.ResolveParams) (any, error) {
	input, _ := r.Args["input"].(gqlMap)
	page, err := gqlPage(input)
	if err != nil {
		return nil, err
	}
	if len(page.Hashes) == 0 {
		return nil, errors.New("files requires infoHashes")
	}
	order, desc, err := gqlOrder(input)
	if err != nil {
		return nil, err
	}
	res, err := a.gqlRead(r.Context, model.Search{Scope: page.Scope, Hashes: page.Hashes, IncludeFiles: true, Limit: 100})
	if err != nil || res.HasMore {
		return nil, errors.New("cannot load torrent files")
	}
	// Sort references rather than materializing every file as a GraphQL object.
	type ref struct {
		t *model.Torrent
		i int
	}
	var refs []ref
	for i := range res.Items {
		t := &res.Items[i]
		if t.Scope != page.Scope || t.Hidden || t.Blocked {
			continue
		}
		if len(refs)+len(t.Files) > 250000 {
			return nil, errors.New("too many files, request fewer hashes")
		}
		for j := range t.Files {
			refs = append(refs, ref{t, j})
		}
	}
	slices.SortStableFunc(refs, func(a, b ref) int {
		if desc {
			a, b = b, a
		}
		x, y := a.t.Files[a.i], b.t.Files[b.i]
		switch order {
		case "size":
			return cmp.Compare(x.Size, y.Size)
		case "path":
			return strings.Compare(x.Path, y.Path)
		case "extension":
			return strings.Compare(path.Ext(x.Path), path.Ext(y.Path))
		default:
			return cmp.Compare(a.i, b.i)
		}
	})
	end := min(page.Offset+page.Limit, len(refs))
	items := []gqlMap{}
	for _, f := range refs[min(page.Offset, end):end] {
		items = append(items, gqlFile(f.t, f.i))
	}
	return gqlMap{"items": items, "totalCount": len(refs), "hasNextPage": end < len(refs)}, nil
}

func (a api) torrentMutation() *gql.Object {
	void := gql.NewScalar(gql.ScalarConfig{Name: "Void", Serialize: func(any) any { return nil }})
	hashes := gql.NewList(gql.NewNonNull(hashType))
	tags := gql.NewList(gql.NewNonNull(gql.String))
	fields := gql.Fields{}
	for _, name := range []string{"putTags", "setTags", "deleteTags"} {
		args := gql.FieldConfigArgument{"scope": {Type: gql.String}, "infoHashes": {Type: hashes}, "tagNames": {Type: tags}}
		if name != "deleteTags" {
			args["infoHashes"].Type = gql.NewNonNull(hashes)
			args["tagNames"].Type = gql.NewNonNull(tags)
		}
		fields[name] = &gql.Field{Type: void, Args: args, Resolve: a.resolveChange}
	}
	input := gqlInput("TorrentReprocessInput", gql.InputObjectConfigFieldMap{
		"scope": {Type: gql.String}, "infoHashes": {Type: gql.NewNonNull(hashes)}, "classifierRematch": {Type: gql.Boolean},
		"classifierWorkflow": {Type: gql.String}, "apisDisabled": {Type: gql.Boolean}, "localSearchDisabled": {Type: gql.Boolean},
	})
	fields["reprocess"] = &gql.Field{Type: void, Args: gql.FieldConfigArgument{"input": {Type: gql.NewNonNull(input)}}, Resolve: a.resolveChange}
	return gqlObject("TorrentMutation", fields)
}

func (a api) resolveChange(r gql.ResolveParams) (any, error) {
	if !isAdmin(r.Context) {
		return nil, errors.New("administrator access required")
	}
	svc, ok := a.backend.(manager)
	if !ok || a.backend.Stats().Mode == "basic" {
		return nil, errors.New("management unavailable")
	}
	args := r.Args
	if r.Info.FieldName == "reprocess" {
		args, _ = r.Args["input"].(gqlMap)
		if workflow, _ := args["classifierWorkflow"].(string); workflow != "" {
			return nil, errors.New("classifier workflows are not supported")
		}
	}
	params, err := gqlPage(args)
	if err != nil {
		return nil, err
	}
	if len(params.Hashes) == 0 {
		return nil, errors.New("explicit infoHashes are required")
	}
	change := model.Change{Scope: params.Scope, Tags: gqlList(args["tagNames"])}
	switch r.Info.FieldName {
	case "putTags":
		change.Action = "add_tags"
	case "setTags":
		change.Action = "set_tags"
	case "deleteTags":
		change.Action = "remove_tags"
	case "reprocess":
		change.Action = "reclassify"
	}
	// Resolve every supplied v1/v2 hash in one query. An unknown or ambiguous
	// hash aborts the entire command before any changes are written.
	params.Limit = 100
	res, err := a.backend.Search(r.Context, params)
	if err != nil || res.HasMore {
		return nil, errors.New("unable to resolve hashes")
	}
	for _, hash := range params.Hashes {
		var id string
		for _, row := range res.Items {
			if row.Scope != params.Scope || row.Hidden || row.Blocked {
				continue
			}
			if row.ID == hash || row.V1 == hash || row.V2 == hash {
				if id != "" && id != row.ID {
					return nil, errors.New("ambiguous hash")
				}
				id = row.ID
			}
		}
		if id == "" {
			return nil, errors.New("unknown hash")
		}
		change.IDs = append(change.IDs, id)
	}
	if change.Validate() != nil {
		return nil, errors.New("invalid tag or hash list")
	}
	if _, err := svc.Manage(r.Context, change); err != nil {
		return nil, errors.New("update not confirmed")
	}
	return nil, nil
}
