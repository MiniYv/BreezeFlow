package actions

import (
	"context"
	"encoding/json"
	"strings"

	"obrt/internal/model"
	"obrt/internal/onebot/actionkit"
)

// MediaInfo describes a cached media entry returned by read-only media queries.
type MediaInfo struct {
	File     string `json:"file"`
	URL      string `json:"url"`
	FileName string `json:"file_name"`
	FileSize int64  `json:"file_size"`
}

// CleanCacheResult reports the files and bytes reclaimed by clean_cache.
type CleanCacheResult struct {
	MediaRemoved int   `json:"media_removed"`
	TempRemoved  int   `json:"temp_removed"`
	BytesFreed   int64 `json:"bytes_freed"`
}

type mediaInfoDeps interface {
	MediaInfo(ctx context.Context, ref string) (MediaInfo, bool, error)
}

type cacheCleanerDeps interface {
	CleanCache(ctx context.Context) (CleanCacheResult, error)
}

var allowedRecordFormats = map[string]bool{
	"mp3":  true,
	"amr":  true,
	"wma":  true,
	"m4a":  true,
	"spx":  true,
	"ogg":  true,
	"wav":  true,
	"flac": true,
	"silk": true,
}

func mediaActions(deps Deps) []def {
	return []def{
		{
			doc: Doc{
				Name: "get_image", Category: "消息", Summary: "获取缓存图片信息",
				Params: []ParamDoc{
					{Name: "file", Type: "string", Required: true, Desc: "图片缓存键、文件名或 URL"},
				},
				Returns: "{ file, url, file_name, file_size }",
			},
			run: func(ctx context.Context, p map[string]json.RawMessage) model.ActionResult {
				return runMediaQuery(ctx, deps, p, "image", false)
			},
		},
		{
			doc: Doc{
				Name: "get_record", Category: "消息", Summary: "获取缓存语音信息",
				Params: []ParamDoc{
					{Name: "file", Type: "string", Required: true, Desc: "语音缓存键、文件名或 URL"},
					{Name: "out_format", Type: "string", Desc: "期望音频格式（wav/mp3/amr/silk 等）"},
				},
				Returns: "{ file, url, file_name, file_size }",
			},
			run: func(ctx context.Context, p map[string]json.RawMessage) model.ActionResult {
				return runMediaQuery(ctx, deps, p, "record", true)
			},
		},
		{
			doc: Doc{
				Name: "get_file", Category: "消息", Summary: "获取缓存文件信息",
				Params: []ParamDoc{
					{Name: "file_id", Type: "string", Desc: "文件 ID 或缓存键（与 file 二选一）"},
					{Name: "file", Type: "string", Desc: "文件名、缓存键或 URL（与 file_id 二选一）"},
				},
				Returns: "{ file, url, file_name, file_size }",
			},
			run: func(ctx context.Context, p map[string]json.RawMessage) model.ActionResult {
				return runGetFile(ctx, deps, p)
			},
		},
		{
			doc: Doc{
				Name: "clean_cache", Category: "信息", Summary: "清理过期媒体缓存与临时文件",
				Returns: "{ media_removed, temp_removed, bytes_freed }",
			},
			run: func(ctx context.Context, _ map[string]json.RawMessage) model.ActionResult {
				cleaner, ok := deps.(cacheCleanerDeps)
				if !ok {
					return model.Fail(model.RetFailed, "cache cleaner unavailable")
				}
				res, err := cleaner.CleanCache(ctx)
				if err != nil {
					return model.Fail(model.RetFailed, "clean_cache: %v", err)
				}
				return model.OK(res)
			},
		},
	}
}

func runMediaQuery(ctx context.Context, deps Deps, p map[string]json.RawMessage, kind string, checkFormat bool) model.ActionResult {
	b := actionkit.New(p)
	ref, _ := b.Str("file")
	if !b.Has("file") {
		b.Required("file")
	}
	var outFmt string
	if checkFormat {
		outFmt, _ = b.Str("out_format")
	}
	if b.Failed() {
		return model.Fail(model.RetBadRequest, "%s", b.Error())
	}
	ref = strings.TrimSpace(ref)
	if ref == "" || strings.ContainsRune(ref, 0) {
		return model.Fail(model.RetBadRequest, "file: is required")
	}
	if checkFormat && strings.TrimSpace(outFmt) != "" {
		f := strings.ToLower(strings.TrimSpace(outFmt))
		if !allowedRecordFormats[f] {
			return model.Fail(model.RetBadRequest, "out_format: unsupported format %q", outFmt)
		}
	}
	return resolveMediaInfo(ctx, deps, kind, ref)
}

func runGetFile(ctx context.Context, deps Deps, p map[string]json.RawMessage) model.ActionResult {
	b := actionkit.New(p)
	fileID, _ := b.Str("file_id")
	fileRef, _ := b.Str("file")
	if b.Failed() {
		return model.Fail(model.RetBadRequest, "%s", b.Error())
	}
	ref := strings.TrimSpace(fileID)
	if ref == "" {
		ref = strings.TrimSpace(fileRef)
	}
	if ref == "" || strings.ContainsRune(ref, 0) {
		return model.Fail(model.RetBadRequest, "file_id or file: is required")
	}
	return resolveMediaInfo(ctx, deps, "file", ref)
}

func resolveMediaInfo(ctx context.Context, deps Deps, kind, ref string) model.ActionResult {
	provider, ok := deps.(mediaInfoDeps)
	if !ok {
		return model.Fail(model.RetFailed, "media cache unavailable")
	}
	info, found, err := provider.MediaInfo(ctx, ref)
	if err != nil {
		return model.Fail(model.RetFailed, "get_%s: %v", kind, err)
	}
	if !found {
		return model.Fail(model.RetFailed, "%s not found in cache", kind)
	}
	return model.OK(map[string]any{
		"file":      info.File,
		"url":       info.URL,
		"file_name": info.FileName,
		"file_size": info.FileSize,
	})
}
