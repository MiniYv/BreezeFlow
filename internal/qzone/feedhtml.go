package qzone

import "strings"

// This file extracts content from the pre-rendered HTML that feeds3_html_more
// embeds in each feed item's "html" field. It is deliberately narrow: it only
// understands the handful of node shapes Qzone emits for a 说说 (a mood post),
// so it avoids pulling in a full HTML parser.
//
// The shapes we read:
//   - <i name="feed_data" data-tid="..." data-uin="..." data-fkey="...">  -> tid
//   - <div class="f-info">text</div>                                     -> content
//   - <a class="img-item" data-originurl="..." data-url3="...">           -> image (skip ads)
//   - <a class="qz_like_btn_v3" data-likecnt="123">                      -> like count
//
// Everything else (comments, avatars, video covers, the passive re-render
// block) is ignored by construction.

// feedHTML carries the parsed fields of one feed's HTML blob.
type feedHTML struct {
	tid      string
	content  string
	complete bool
	images   []string
	likeCnt  string
}

// token is a minimal HTML tag with its attribute map.
type htmlToken struct {
	name  string
	attrs map[string]string
	raw   string
}

// classList returns the whitespace-separated class tokens of a tag.
func (t *htmlToken) class() string { return t.attrs["class"] }

func (t *htmlToken) hasClass(name string) bool {
	for _, c := range strings.Fields(t.class()) {
		if c == name {
			return true
		}
	}
	return false
}

// parseFeedHTML tokenizes one feed's HTML and extracts the fields we expose.
// The HTML is the escaped form inside the JS literal, so \x3C etc. have already
// been decoded by parseJsLiteral before this runs.
func parseFeedHTML(html string) feedHTML {
	res := feedHTML{complete: true}
	if html == "" {
		return res
	}
	i := 0
	n := len(html)
	var fInfoText strings.Builder

	for i < n {
		// Find the next '<'.
		lt := strings.IndexByte(html[i:], '<')
		if lt < 0 {
			break
		}
		lt += i
		// Skip text up to '<' (we only want tag-bound text in .f-info, handled
		// when we find that tag).
		i = lt
		if strings.HasPrefix(html[i:], "<!--") {
			end := strings.Index(html[i:], "-->")
			if end < 0 {
				break
			}
			i += end + 3
			continue
		}
		// Parse the tag.
		tok, next := parseHTMLTag(html, i)
		if tok == nil {
			i++
			continue
		}
		i = next

		switch {
		case tok.name == "i" && tok.attrs["name"] == "feed_data":
			res.tid = tok.attrs["data-tid"]
			if res.tid == "" {
				res.tid = tok.attrs["data-fkey"]
			}
		case tok.hasClass("f-info"):
			// The text content is between this tag and its closing </div>.
			res.content = extractTagText(html, i, "div")
			res.complete = !strings.Contains(res.content, "") // no fold marker observed
		case tok.hasClass("img-item"):
			if u := pickImageURL(tok.attrs); u != "" && !isAdURL(u) {
				res.images = append(res.images, u)
			}
		case tok.hasClass("qz_like_btn_v3"):
			if c := tok.attrs["data-likecnt"]; c != "" && res.likeCnt == "" {
				res.likeCnt = c
			}
		}
	}

	_ = fInfoText
	return res
}

// extractTagText returns the raw text between an opening tag (whose '>' we are
// positioned just past) and its closing tag of the same name.
func extractTagText(html string, start int, name string) string {
	close := "</" + name
	end := strings.Index(html[start:], close)
	if end < 0 {
		// Fall back to the next '<'.
		end = strings.IndexByte(html[start:], '<')
		if end < 0 {
			end = len(html) - start
		}
	}
	return strings.TrimSpace(html[start : start+end])
}

// pickImageURL chooses the highest-quality image URL from an .img-item node.
func pickImageURL(attrs map[string]string) string {
	for _, k := range []string{"data-originurl", "data-url3", "data-url2", "data-url1"} {
		if v := attrs[k]; v != "" {
			return normalizeImageURL(v)
		}
	}
	return ""
}

func normalizeImageURL(v string) string {
	v = strings.TrimSpace(v)
	if strings.HasPrefix(v, "//") {
		v = "https:" + v
	}
	if strings.HasPrefix(v, "http://") || strings.HasPrefix(v, "https://") {
		return v
	}
	return ""
}

// isAdURL rejects Qzone's in-feed ad carousels (gdt.qq.com) which are not the
// author's own images.
func isAdURL(u string) bool {
	return strings.Contains(u, "gdt.qq.com") || strings.Contains(u, "c.gdt.qq.com")
}

// parseHTMLTag parses the tag starting at '<' (index i) and returns the token
// plus the index just past its closing '>'. It returns (nil, i+1) for a non-tag.
func parseHTMLTag(html string, i int) (*htmlToken, int) {
	if i >= len(html) || html[i] != '<' {
		return nil, i + 1
	}
	// Skip '<' and optional '/'.
	j := i + 1
	if j < len(html) && html[j] == '/' {
		return nil, j + 1 // closing tag; no attributes to read
	}
	// Read the tag name.
	nameStart := j
	for j < len(html) && (isTagNameByte(html[j])) {
		j++
	}
	name := html[nameStart:j]
	if name == "" {
		return nil, i + 1
	}
	tok := &htmlToken{name: strings.ToLower(name), attrs: map[string]string{}}
	// Read attributes until '>' or '/>'.
	for j < len(html) {
		// Skip whitespace.
		for j < len(html) && isWS(html[j]) {
			j++
		}
		if j >= len(html) {
			break
		}
		if html[j] == '>' {
			j++
			break
		}
		if html[j] == '/' && j+1 < len(html) && html[j+1] == '>' {
			j += 2
			break
		}
		// Read attr name.
		an := j
		for j < len(html) && !isWS(html[j]) && html[j] != '=' && html[j] != '>' {
			j++
		}
		attrName := strings.ToLower(html[an:j])
		// Skip whitespace before '='.
		for j < len(html) && isWS(html[j]) {
			j++
		}
		if j < len(html) && html[j] == '=' {
			j++
			for j < len(html) && isWS(html[j]) {
				j++
			}
			var val string
			if j < len(html) && (html[j] == '"' || html[j] == '\'') {
				q := html[j]
				j++
				vs := j
				for j < len(html) && html[j] != q {
					j++
				}
				val = html[vs:j]
				j++ // closing quote
			} else {
				vs := j
				for j < len(html) && !isWS(html[j]) && html[j] != '>' {
					j++
				}
				val = html[vs:j]
			}
			if attrName != "" {
				tok.attrs[attrName] = unescapeHTMLAttr(val)
			}
		}
	}
	return tok, j
}

func isWS(c byte) bool { return c == ' ' || c == '\t' || c == '\n' || c == '\r' }

func isTagNameByte(c byte) bool {
	return c == '-' || c == '_' || c == ':' ||
		(c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
}

func unescapeHTMLAttr(s string) string {
	s = strings.ReplaceAll(s, "&amp;", "&")
	s = strings.ReplaceAll(s, "&quot;", "\"")
	s = strings.ReplaceAll(s, "&#39;", "'")
	s = strings.ReplaceAll(s, "&lt;", "<")
	s = strings.ReplaceAll(s, "&gt;", ">")
	return s
}
