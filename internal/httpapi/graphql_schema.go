package httpapi

import (
	"cmp"
	"fmt"
	"path"
	"strconv"
	"strings"
	"time"

	gql "github.com/graphql-go/graphql"
	"github.com/graphql-go/graphql/language/ast"
	"magnetharvester/internal/model"
)

func gqlHash(v any) any {
	h, ok := v.(string)
	if !ok || !validHash(h) {
		return nil
	}
	return strings.ToLower(h)
}

var (
	hashType    = gql.NewScalar(gql.ScalarConfig{Name: "Hash20", Serialize: gqlHash, ParseValue: gqlHash, ParseLiteral: func(v ast.Value) any { return gqlHash(gql.String.ParseLiteral(v)) }})
	yearType    = gql.NewScalar(gql.ScalarConfig{Name: "Year", Serialize: gql.Int.Serialize, ParseValue: gql.Int.ParseValue, ParseLiteral: gql.Int.ParseLiteral})
	contentType = gqlEnum("ContentType", "movie tv_show music ebook comic audiobook game software xxx other")
	fileType    = gqlEnum("FileType", "archive audio data document image software subtitles video")
)

// Sizes are decimal strings because GraphQL Int is a signed 32-bit number.
func gqlFileSchema() *gql.Object {
	return gqlObject("TorrentFile", gqlFields(gql.Fields{
		"infoHash": {Type: hashType}, "index": {Type: gql.Int}, "fileType": {Type: fileType},
	}, gql.String, "path extension size createdAt updatedAt"))
}

func gqlTorrentSchema(file *gql.Object) *gql.Object {
	source := gqlObject("TorrentSourceInfo", gqlFields(gqlFields(gql.Fields{}, gql.Int, "seeders leechers"), gql.String, "key name importId"))
	fields := gql.Fields{
		"infoHash": {Type: hashType}, "filesStatus": {Type: gqlEnum("FilesStatus", "no_info single multi over_threshold")},
		"fileType": {Type: fileType}, "fileTypes": {Type: gql.NewList(fileType)}, "files": {Type: gql.NewList(file)},
		"sources": {Type: gql.NewList(source)}, "tagNames": {Type: gql.NewList(gql.String)},
	}
	gqlFields(fields, gql.String, "id name scope size infoHashV2 extension magnetUri createdAt updatedAt")
	gqlFields(fields, gql.Boolean, "private hasFilesInfo singleFile")
	gqlFields(fields, gql.Int, "filesCount seeders leechers")
	return gqlObject("Torrent", fields)
}

func gqlContentSchema(language *gql.Object) *gql.Object {
	source := gqlObject("MetadataSource", gqlFields(gql.Fields{}, gql.String, "key name"))
	attribute := gqlObject("ContentAttribute", gqlFields(gql.Fields{"metadataSource": {Type: source}}, gql.String, "source key value createdAt updatedAt"))
	collection := gqlObject("ContentCollection", gqlFields(gql.Fields{"metadataSource": {Type: source}}, gql.String, "type source id name createdAt updatedAt"))
	link := gqlObject("ExternalLink", gql.Fields{"metadataSource": {Type: source}, "url": {Type: gql.String}})
	fields := gql.Fields{
		"type": {Type: contentType}, "releaseYear": {Type: yearType}, "adult": {Type: gql.Boolean}, "originalLanguage": {Type: language},
		"attributes": {Type: gql.NewList(attribute)}, "collections": {Type: gql.NewList(collection)},
		"metadataSource": {Type: source}, "externalLinks": {Type: gql.NewList(link)}, "genres": {Type: gql.NewList(gql.String)},
	}
	gqlFields(fields, gql.Int, "runtime voteCount tmdbId")
	gqlFields(fields, gql.Float, "popularity voteAverage")
	gqlFields(fields, gql.String, "source id title releaseDate originalTitle overview createdAt updatedAt posterPath imdbId")
	return gqlObject("Content", fields)
}

func gqlItemSchema(file *gql.Object) *gql.Object {
	language := gqlObject("LanguageInfo", gqlFields(gql.Fields{}, gql.String, "id name"))
	season := gqlObject("Season", gql.Fields{"season": {Type: gql.Int}, "episodes": {Type: gql.NewList(gql.Int)}})
	episodes := gqlObject("Episodes", gql.Fields{"label": {Type: gql.String}, "seasons": {Type: gql.NewList(season)}})
	fields := gql.Fields{
		"id": {Type: gql.ID}, "infoHash": {Type: hashType}, "torrent": {Type: gqlTorrentSchema(file)},
		"contentType": {Type: contentType}, "content": {Type: gqlContentSchema(language)},
		"languages": {Type: gql.NewList(language)}, "episodes": {Type: episodes},
	}
	gqlFields(fields, gql.String, "contentSource contentId title videoResolution videoSource videoCodec video3d videoModifier releaseGroup publishedAt createdAt updatedAt")
	gqlFields(fields, gql.Int, "seeders leechers")
	return gqlObject("TorrentContent", fields)
}

func gqlFileType(category string) string {
	switch category {
	case "book":
		return "document"
	case "", "other":
		return "data"
	default:
		return category
	}
}
func gqlDate(t time.Time) any {
	if t.IsZero() {
		return nil
	}
	return t.UTC().Format(time.RFC3339Nano)
}
func gqlOptional[T comparable](v T) any {
	var zero T
	if v == zero {
		return nil
	}
	return v
}
func gqlFile(t *model.Torrent, index int) gqlMap {
	f := t.Files[index]
	return gqlMap{"infoHash": cmp.Or(t.V1, t.V2), "index": index, "size": strconv.FormatUint(f.Size, 10),
		"path": f.Path, "extension": gqlOptional(strings.TrimPrefix(path.Ext(f.Path), ".")),
		"fileType": gqlFileType(model.Classify(f.Path, nil)), "createdAt": gqlDate(t.FirstSeen), "updatedAt": gqlDate(t.LastSeen)}
}

func gqlCatalogItem(t *model.Torrent, withFiles bool) gqlMap {
	hash, title := cmp.Or(t.V1, t.V2), cmp.Or(t.Title, t.Name)
	created, updated := gqlDate(t.FirstSeen), gqlDate(t.LastSeen)
	var sd, lc any
	if t.Seeders != nil {
		sd = *t.Seeders
	}
	if t.Leechers != nil {
		lc = *t.Leechers
	}
	sources := []gqlMap{}
	for _, key := range t.Sources {
		sources = append(sources, gqlMap{"key": key, "name": key})
	}
	if len(sources) == 0 && t.Source != "" {
		sources = append(sources, gqlMap{"key": t.Source, "name": t.Source})
	}
	state := "no_info"
	switch {
	case t.FileCount == 0:
	case !t.HasFilesInfo && len(t.Files) < int(t.FileCount):
		state = "over_threshold"
	case t.FileCount == 1:
		state = "single"
	default:
		state = "multi"
	}
	fileKind := gqlFileType(t.Category)
	torrent := gqlMap{
		"id": t.ID, "scope": t.Scope, "infoHash": hash, "infoHashV2": gqlOptional(t.V2), "name": t.Name, "size": strconv.FormatUint(t.TotalSize, 10),
		"private": t.Private, "magnetUri": magnet(*t), "filesCount": t.FileCount, "filesStatus": state, "singleFile": t.FileCount == 1,
		"fileType": fileKind, "fileTypes": []string{fileKind}, "hasFilesInfo": state == "single" || state == "multi",
		"sources": sources, "tagNames": append([]string{}, t.Tags...), "seeders": sd, "leechers": lc, "createdAt": created, "updatedAt": updated,
	}
	if t.FileCount == 1 {
		torrent["extension"] = gqlOptional(strings.TrimPrefix(path.Ext(t.Name), "."))
	}
	if withFiles {
		files := make([]gqlMap, len(t.Files))
		for i := range files {
			files[i] = gqlFile(t, i)
		}
		torrent["files"] = files
	}
	if t.Category == "" {
		torrent["fileType"], torrent["fileTypes"] = nil, []string{}
	}
	if t.FileCount == 0 {
		torrent["filesCount"], torrent["singleFile"] = nil, nil
	}
	if t.ContentType == "" && t.Title == "" && t.IMDBID == "" && t.TMDBID == 0 {
		return gqlMap{"id": t.ID, "infoHash": hash, "title": title, "torrent": torrent, "seeders": sd, "leechers": lc, "publishedAt": created, "createdAt": created, "updatedAt": updated}
	}
	source := gqlMap{"key": "local", "name": "MagnetHarvester"}
	contentID := t.ID
	links := []gqlMap{}
	if t.IMDBID != "" {
		source = gqlMap{"key": "imdb", "name": "IMDb"}
		contentID = t.IMDBID
		links = append(links, gqlMap{"metadataSource": source, "url": "https://www.imdb.com/title/" + contentID + "/"})
	}
	if t.TMDBID > 0 {
		source = gqlMap{"key": "tmdb", "name": "TMDB"}
		contentID = strconv.Itoa(t.TMDBID)
		kind := "movie"
		if t.ContentType == "tv_show" {
			kind = "tv"
		}
		links = append(links, gqlMap{"metadataSource": source, "url": "https://www.themoviedb.org/" + kind + "/" + contentID})
	}
	attrs := []gqlMap{}
	for _, genre := range t.Genres {
		attrs = append(attrs, gqlMap{"metadataSource": source, "source": source["key"], "key": "genre", "value": genre, "createdAt": created, "updatedAt": updated})
	}
	content := gqlMap{"id": contentID, "type": gqlOptional(t.ContentType), "title": title, "releaseYear": gqlOptional(t.Year), "adult": t.ContentType == "xxx",
		"overview": gqlOptional(t.Overview), "posterPath": gqlOptional(t.PosterPath), "imdbId": gqlOptional(t.IMDBID), "tmdbId": gqlOptional(t.TMDBID),
		"genres": t.Genres, "attributes": attrs, "collections": []gqlMap{}, "externalLinks": links, "metadataSource": source, "source": source["key"],
		"createdAt": created, "updatedAt": updated}
	langs := []gqlMap{}
	for _, lang := range t.Languages {
		langs = append(langs, gqlMap{"id": lang, "name": lang})
	}
	row := gqlMap{"id": t.ID, "infoHash": hash, "contentType": gqlOptional(t.ContentType), "title": title, "contentSource": source["key"], "contentId": contentID,
		"torrent": torrent, "content": content, "languages": langs, "releaseGroup": gqlOptional(t.ReleaseGroup), "seeders": sd, "leechers": lc,
		"publishedAt": created, "createdAt": created, "updatedAt": updated,
		"videoResolution": gqlFacetValue("resolution", t.Resolution), "videoSource": gqlFacetValue("video_source", t.VideoSource), "videoCodec": gqlFacetValue("codec", t.Codec)}
	if t.ContentType == "movie" || t.ContentType == "tv_show" {
		row["video3d"] = gqlOptional(video3D(t.Name))
	}
	if t.Season > 0 || t.Episode > 0 {
		label := fmt.Sprintf("S%02d", t.Season)
		nums := []int{}
		if t.Episode > 0 {
			nums = append(nums, t.Episode)
			label += fmt.Sprintf("E%02d", t.Episode)
		}
		row["episodes"] = gqlMap{"label": label, "seasons": []gqlMap{{"season": t.Season, "episodes": nums}}}
	}
	return row
}
