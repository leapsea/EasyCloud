// Package mimetypes 补全常见视频格式的 MIME 类型。Go 从系统表读取扩展名类型，而精简
// 容器里没有这张表：.mkv、.avi 等会得到空类型，网页便不把它们当作视频打开。
package mimetypes

import "mime"

// .ts 有意不在其中：它更可能是 TypeScript 源码。
var video = map[string]string{
	".mkv": "video/x-matroska", ".avi": "video/x-msvideo", ".mov": "video/quicktime", ".m4v": "video/x-m4v",
	".wmv": "video/x-ms-wmv", ".asf": "video/x-ms-asf", ".flv": "video/x-flv", ".f4v": "video/x-f4v",
	".m2ts": "video/mp2t", ".mts": "video/mp2t", ".mpg": "video/mpeg", ".mpeg": "video/mpeg", ".vob": "video/mpeg",
	".3gp": "video/3gpp", ".ogv": "video/ogg", ".rm": "video/vnd.rn-realvideo", ".rmvb": "video/vnd.rn-realvideo",
	".webm": "video/webm",
}

func init() {
	for ext, typ := range video {
		// 内置表把 .webm 记为 audio/webm，需要覆盖；其余以系统表为准。
		if cur := mime.TypeByExtension(ext); cur == "" || cur == "audio/webm" {
			_ = mime.AddExtensionType(ext, typ)
		}
	}
}
