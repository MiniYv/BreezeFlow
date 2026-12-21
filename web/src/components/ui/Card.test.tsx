import { render } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { Card } from "./Card";

// Regression guard for the "card jitters while the mouse moves" bug: a hover
// transform makes the hover state flip back and forth under the pointer.
describe("Card", () => {
  it("does not move or blur on hover", () => {
    const { container } = render(<Card>content</Card>);
    const section = container.querySelector("section") as HTMLElement;
    const cls = section.className;
    expect(cls).not.toContain("translate");
    expect(cls).not.toContain("scale-");
    expect(cls).not.toContain("backdrop-blur");
    expect(cls).not.toContain("flow-lift");
    expect(cls).not.toContain("hover:-translate");
    expect(cls).not.toContain("active:scale");
  });

  it("puts the Q-bounce lift on the absolute backdrop, not the content", () => {
    const { container } = render(<Card>content</Card>);
    const section = container.querySelector("section") as HTMLElement;
    const backdrop = section.querySelector("div[aria-hidden='true']") as HTMLElement;
    const content = section.querySelector("div.relative") as HTMLElement;

    expect(backdrop.className).toContain("absolute");
    expect(backdrop.className).toContain("pointer-events-none");
    expect(backdrop.className).toContain("group-hover:-translate-y-1");
    expect(backdrop.className).toContain("cubic-bezier(0.34,1.56,0.64,1)");
    expect(backdrop.className).not.toContain("transition-all");

    // The text layer must stay free of transforms/transitions that blur text.
    expect(content.className).not.toContain("translate");
    expect(content.className).not.toContain("transform");
    expect(content.className).not.toContain("transition");
  });
});
