import { createElement, type ReactNode } from "react";

// Lightweight Markdown renderer built on React elements. Because every node is
// text or a whitelisted element, raw HTML can never be interpreted as markup.

export function isSafeHttpUrl(raw: string): boolean {
  const value = (raw || "").trim();
  if (!value) return false;
  // Control characters and whitespace are not valid inside a link target and
  // are a common obfuscation trick for javascript: payloads.
  if (/[\u0000-\u001f\u007f\s]/.test(value)) return false;
  try {
    const url = new URL(value);
    return url.protocol === "http:" || url.protocol === "https:";
  } catch {
    return false;
  }
}

const LINK_RE = /^\[([^\]]*)\]\(([^)\s]+)(?:\s+"[^"]*")?\)/;
const IMAGE_RE = /^!\[([^\]]*)\]\(([^)\s]+)(?:\s+"[^"]*")?\)/;

function renderInline(text: string, keyPrefix: string): ReactNode[] {
  const out: ReactNode[] = [];
  let buffer = "";
  let seq = 0;
  let i = 0;

  const flush = () => {
    if (buffer) {
      out.push(buffer);
      buffer = "";
    }
  };

  while (i < text.length) {
    const ch = text[i];

    if (ch === "!" && text[i + 1] === "[") {
      const match = IMAGE_RE.exec(text.slice(i));
      if (match) {
        flush();
        // Same-origin /media paths and http(s) URLs are safe to render; anything
        // else (javascript:, data:, protocol-relative) degrades to plain alt text.
        const imgUrl = match[2];
        // Only same-origin /media blobs render: an external image URL in a post
        // would leak a reader's IP to a third-party tracker.
        const safeImage = /^\/media\/[A-Za-z0-9._-]+$/.test(imgUrl);
        if (safeImage) {
          out.push(
            createElement("img", {
              key: `${keyPrefix}-img${seq++}`,
              src: imgUrl,
              alt: match[1] || "image",
              loading: "lazy",
              className: "my-2 max-h-96 max-w-full cursor-zoom-in rounded-xl border border-black/5",
            }),
          );
        } else {
          out.push(
            createElement("span", { key: `${keyPrefix}-img${seq++}`, className: "text-flow-mute" }, match[1] || "image"),
          );
        }
        i += match[0].length;
        continue;
      }
    }

    if (ch === "`") {
      const end = text.indexOf("`", i + 1);
      if (end > i + 1) {
        flush();
        out.push(
          createElement(
            "code",
            { key: `${keyPrefix}-c${seq++}`, className: "rounded bg-black/5 px-1 py-0.5 font-mono text-[0.9em]" },
            text.slice(i + 1, end),
          ),
        );
        i = end + 1;
        continue;
      }
    }

    if (text.startsWith("**", i)) {
      const end = text.indexOf("**", i + 2);
      if (end > i + 2) {
        flush();
        const inner = text.slice(i + 2, end);
        out.push(
          createElement(
            "strong",
            { key: `${keyPrefix}-b${seq++}`, className: "font-semibold" },
            ...renderInline(inner, `${keyPrefix}-b${seq}`),
          ),
        );
        i = end + 2;
        continue;
      }
    }

    if (ch === "*" && text[i + 1] !== "*") {
      const end = text.indexOf("*", i + 1);
      if (end > i + 1) {
        flush();
        const inner = text.slice(i + 1, end);
        out.push(
          createElement(
            "em",
            { key: `${keyPrefix}-i${seq++}`, className: "italic" },
            ...renderInline(inner, `${keyPrefix}-i${seq}`),
          ),
        );
        i = end + 1;
        continue;
      }
    }

    if (ch === "[") {
      const match = LINK_RE.exec(text.slice(i));
      if (match) {
        flush();
        const label = match[1];
        const href = match[2];
        if (isSafeHttpUrl(href)) {
          out.push(
            createElement(
              "a",
              {
                key: `${keyPrefix}-a${seq++}`,
                href,
                target: "_blank",
                rel: "noopener noreferrer",
                className: "break-all text-flow-teal underline underline-offset-2",
              },
              ...renderInline(label || href, `${keyPrefix}-a${seq}`),
            ),
          );
        } else {
          out.push(createElement("span", { key: `${keyPrefix}-x${seq++}` }, label || href));
        }
        i += match[0].length;
        continue;
      }
    }

    buffer += ch;
    i += 1;
  }

  flush();
  return out;
}

const HEADING_CLASS: Record<number, string> = {
  1: "text-xl font-semibold",
  2: "text-lg font-semibold",
  3: "text-base font-semibold",
  4: "text-sm font-semibold",
};

export function renderMarkdown(source: string): ReactNode[] {
  const lines = String(source ?? "").replace(/\r\n?/g, "\n").split("\n");
  const blocks: ReactNode[] = [];
  const paragraph: string[] = [];
  let key = 0;
  let i = 0;

  const flushParagraph = () => {
    if (paragraph.length === 0) return;
    const text = paragraph.join("\n");
    paragraph.length = 0;
    blocks.push(
      createElement(
        "p",
        { key: `p${key++}`, className: "whitespace-pre-wrap break-words text-sm leading-relaxed text-flow-ink" },
        ...renderInline(text, `p${key}`),
      ),
    );
  };

  while (i < lines.length) {
    const line = lines[i];

    if (line.trim().startsWith("```")) {
      flushParagraph();
      const body: string[] = [];
      i += 1;
      while (i < lines.length && !lines[i].trim().startsWith("```")) {
        body.push(lines[i]);
        i += 1;
      }
      i += 1;
      blocks.push(
        createElement(
          "pre",
          {
            key: `pre${key++}`,
            className: "overflow-x-auto rounded-xl bg-black/[0.04] p-3 font-mono text-xs leading-relaxed text-flow-ink",
          },
          createElement("code", null, body.join("\n")),
        ),
      );
      continue;
    }

    const heading = /^(#{1,6})\s+(.*)$/.exec(line);
    if (heading) {
      flushParagraph();
      const level = Math.min(heading[1].length, 4);
      const tag = `h${level}`;
      blocks.push(
        createElement(
          tag,
          { key: `h${key++}`, className: `mt-3 mb-1 text-flow-ink ${HEADING_CLASS[level]}` },
          ...renderInline(heading[2], `h${key}`),
        ),
      );
      i += 1;
      continue;
    }

    if (/^\s*>\s?/.test(line)) {
      flushParagraph();
      const quote: string[] = [];
      while (i < lines.length && /^\s*>\s?/.test(lines[i])) {
        quote.push(lines[i].replace(/^\s*>\s?/, ""));
        i += 1;
      }
      blocks.push(
        createElement(
          "blockquote",
          { key: `q${key++}`, className: "border-l-2 border-flow-teal pl-3 text-flow-mute" },
          createElement(
            "p",
            { className: "whitespace-pre-wrap break-words text-sm leading-relaxed" },
            ...renderInline(quote.join("\n"), `q${key}`),
          ),
        ),
      );
      continue;
    }

    if (/^\s*[-*+]\s+/.test(line)) {
      flushParagraph();
      const items: string[] = [];
      while (i < lines.length) {
        const match = /^\s*[-*+]\s+(.*)$/.exec(lines[i]);
        if (!match) break;
        items.push(match[1]);
        i += 1;
      }
      blocks.push(
        createElement(
          "ul",
          { key: `ul${key++}`, className: "list-disc space-y-1 pl-5 text-flow-ink" },
          ...items.map((item, index) =>
            createElement(
              "li",
              { key: `li${key}-${index}`, className: "whitespace-pre-wrap break-words text-sm" },
              ...renderInline(item, `li${key}-${index}`),
            ),
          ),
        ),
      );
      continue;
    }

    if (/^\s*\d+[.)]\s+/.test(line)) {
      flushParagraph();
      const items: string[] = [];
      while (i < lines.length) {
        const match = /^\s*\d+[.)]\s+(.*)$/.exec(lines[i]);
        if (!match) break;
        items.push(match[1]);
        i += 1;
      }
      blocks.push(
        createElement(
          "ol",
          { key: `ol${key++}`, className: "list-decimal space-y-1 pl-5 text-flow-ink" },
          ...items.map((item, index) =>
            createElement(
              "li",
              { key: `oli${key}-${index}`, className: "whitespace-pre-wrap break-words text-sm" },
              ...renderInline(item, `oli${key}-${index}`),
            ),
          ),
        ),
      );
      continue;
    }

    if (line.trim() === "") {
      flushParagraph();
      i += 1;
      continue;
    }

    paragraph.push(line);
    i += 1;
  }

  flushParagraph();
  return blocks;
}
