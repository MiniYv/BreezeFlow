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
});
