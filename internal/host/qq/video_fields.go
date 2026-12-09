package qq

import "strconv"

// The bridge restores thumbPath's native Map type after JSON transport.
func videoFields(name, path, md5 string, size int, meta *VideoMeta, thumb map[string]any, thumbSize int, thumbMD5 string, width, height int64) map[string]any {
	return map[string]any{
		"fileName":    name,
		"filePath":    path,
		"videoMd5":    md5,
		"md5HexStr":   md5,
		"fileSize":    strconv.Itoa(size),
		"fileTime":    meta.DurationMS / 1000,
		"duration":    meta.DurationMS,
		"picWidth":    meta.Width,
		"picHeight":   meta.Height,
		"thumbPath":   thumb,
		"thumbSize":   thumbSize,
		"thumbMd5":    thumbMD5,
		"thumbWidth":  width,
		"thumbHeight": height,
		"fileFormat":  0,
		"transStatus": 0,
		"progress":    0,
		"fileUuid":    "",
		"fileSubId":   "",
	}
}
