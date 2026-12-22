import { describe, expect, it } from "vitest";
import { instanceDisplayName } from "./useInstanceDirectory";

describe("instanceDisplayName", () => {
  it("uses the QQ number only when the nickname is genuinely missing", () => {
    const name = instanceDisplayName({ id: "qq-100001", uin: 100001, nickname: "" });
    expect(name).toBe("100001");
    expect(instanceDisplayName({ id: "qq-0", uin: 0, nickname: "" })).toBe("");
  });

  it("uses the live nickname when present", () => {
    expect(instanceDisplayName({ id: "qq-100001", uin: 100001, nickname: "Live Nick" })).toBe("Live Nick");
  });
});
