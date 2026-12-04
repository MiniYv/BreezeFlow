package segment

import "fmt"

type Segment = map[string]any

func build(typ string, data map[string]any) Segment {
	return Segment{"type": typ, "data": data}
}

func Text(s string) Segment { return build("text", map[string]any{"text": s}) }

func At(uin int64) Segment {
	return build("at", map[string]any{"qq": fmt.Sprintf("%d", uin)})
}

func AtAll() Segment { return build("at", map[string]any{"qq": "all"}) }

func Face(id int) Segment {
	return build("face", map[string]any{"id": fmt.Sprintf("%d", id)})
}

func Reply(messageID int32) Segment {
	return build("reply", map[string]any{"id": fmt.Sprintf("%d", messageID)})
}

func Image(file string) Segment {
	return build("image", map[string]any{"file": file})
}

func Record(file string) Segment {
	return build("record", map[string]any{"file": file})
}

func Video(file string) Segment {
	return build("video", map[string]any{"file": file})
}

func File(file, name string) Segment {
	return build("file", map[string]any{"file": file, "name": name})
}

func Forward(id string) Segment {
	return build("forward", map[string]any{"id": id})
}

func JSON(data string) Segment {
	return build("json", map[string]any{"data": data})
}

func XML(data string) Segment {
	return build("xml", map[string]any{"data": data})
}

func Markdown(content string) Segment {
	return build("markdown", map[string]any{"data": map[string]any{"content": content}})
}
