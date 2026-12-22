import { render } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { isSafeHttpUrl, renderMarkdown } from "./markdown";
import { MarkdownView } from "@/components/community/MarkdownView";

describe("markdown", () => {
  it("renders headings, emphasis, code, lists, quotes and safe links", () => {
    const source = [
      "## Heading",
      "",
      "**bold** and *italic* and `inline`",
      "",
      "- one",
      "- two",
      "",
      "1. first",
      "2. second",
      "",
      "> quoted line",
      "",
      "[docs](https://example.com/path?q=1)",
      "",
      "```js",
      "const x = 1 < 2;",
      "```",
    ].join("\n");
    const { container } = render(<MarkdownView source={source} />);

    expect(container.querySelector("h2")?.textContent).toBe("Heading");
    expect(container.querySelector("strong")?.textContent).toBe("bold");
    expect(container.querySelector("em")?.textContent).toBe("italic");
    expect(container.querySelector("p code")?.textContent).toBe("inline");
    expect(container.querySelectorAll("ul li")).toHaveLength(2);
    expect(container.querySelectorAll("ol li")).toHaveLength(2);
    expect(container.querySelector("blockquote")?.textContent).toContain("quoted line");
    const link = container.querySelector("a");
    expect(link?.getAttribute("href")).toBe("https://example.com/path?q=1");
    expect(link?.getAttribute("target")).toBe("_blank");
    expect(link?.getAttribute("rel")).toBe("noopener noreferrer");
    expect(container.querySelector("pre code")?.textContent).toContain("const x = 1 < 2;");
  });

  it("never interprets raw HTML or script tags", () => {
    const payload = [
      '<script>alert("xss")</script>',
      "",
      '<img src="x" onerror="alert(1)">',
      "",
      "[click](javascript:alert(1))",
      "",
      "[data](data:text/html;base64,PHNjcmlwdD4=)",
      "",
      '[ok](https://example.com/safe "title")',
    ].join("\n");
    const { container } = render(<div>{renderMarkdown(payload)}</div>);

    expect(container.querySelector("script")).toBeNull();
    expect(container.querySelector("img")).toBeNull();
    const anchors = Array.from(container.querySelectorAll("a"));
    expect(anchors).toHaveLength(1);
    expect(anchors[0].getAttribute("href")).toBe("https://example.com/safe");
    expect(anchors[0].getAttribute("rel")).toBe("noopener noreferrer");
    expect(anchors[0].getAttribute("target")).toBe("_blank");
    // Raw HTML stays inert text.
    expect(container.textContent).toContain("<script>");
    expect(container.textContent).not.toContain("javascript:");
  });

  it("renders same-origin media images and never external trackers", () => {
    const { container } = render(
      <div>{renderMarkdown("![tracker](https://evil.example/pixel.png)\n\n![local](/media/abc123.png)")}</div>,
    );
    const images = container.querySelectorAll("img");
    expect(images).toHaveLength(1);
    expect(images[0].getAttribute("src")).toBe("/media/abc123.png");
    expect(container.textContent).toContain("tracker");
  });

  it("validates link protocols", () => {
    expect(isSafeHttpUrl("https://example.com/a")).toBe(true);
    expect(isSafeHttpUrl("http://example.com/a")).toBe(true);
    expect(isSafeHttpUrl("javascript:alert(1)")).toBe(false);
    expect(isSafeHttpUrl("JAVASCRIPT:alert(1)")).toBe(false);
    expect(isSafeHttpUrl("data:text/html,<script>")).toBe(false);
    expect(isSafeHttpUrl("//evil.example/x")).toBe(false);
    expect(isSafeHttpUrl("https://example.com/a b")).toBe(false);
    expect(isSafeHttpUrl("")).toBe(false);
  });
});
