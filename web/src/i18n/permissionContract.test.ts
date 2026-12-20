import { readFileSync } from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { describe, expect, it } from "vitest";
import zhPermissions from "./zh-CN/permissions";
import enPermissions from "./en-US/permissions";
import jaPermissions from "./ja-JP/permissions";
import zhInstances from "./zh-CN/instances";
import enInstances from "./en-US/instances";
import jaInstances from "./ja-JP/instances";

function keyPaths(value: unknown, prefix = ""): string[] {
  if (typeof value !== "object" || value === null) return [prefix];
  return Object.keys(value as Record<string, unknown>)
    .flatMap((key) => keyPaths((value as Record<string, unknown>)[key], prefix ? `${prefix}.${key}` : key))
    .sort();
}

function collectStrings(value: unknown): string[] {
  if (typeof value === "string") return [value];
  if (typeof value !== "object" || value === null) return [];
  return Object.values(value as Record<string, unknown>).flatMap(collectStrings);
}

const pageDir = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "../pages");
const readPage = (name: string) => readFileSync(path.join(pageDir, name), "utf8");

describe("permission i18n contract", () => {
  it("keeps the permissions language packs structurally identical", () => {
    const zh = keyPaths(zhPermissions);
    expect(keyPaths(enPermissions)).toEqual(zh);
    expect(keyPaths(jaPermissions)).toEqual(zh);
    expect(zh).toContain("title");
    expect(zh).toContain("editor.noSelectableWarning");
    expect(zh).toContain("rate.perDay");
  });

  it("keeps the instances language packs complete for permission and concurrency fields", () => {
    const zh = keyPaths(zhInstances);
    expect(keyPaths(enInstances)).toEqual(zh);
    expect(keyPaths(jaInstances)).toEqual(zh);
    for (const key of [
      "server.permissionGroup",
      "server.permissionGroupHint",
      "server.boundGroup",
      "server.rateOverride",
      "server.rateOverrideEnable",
      "server.rateLimitUnlimited",
      "server.concurrencyOverride",
      "server.concurrencyOverrideEnable",
      "server.concurrencyUnlimited",
      "server.concurrencyWait",
      "server.instanceConcurrencyTitle",
      "server.instanceConcurrencyHint",
      "server.instanceConcurrencyEnable",
      "server.instanceConcurrencyUnlimited",
    ]) {
      expect(zh).toContain(key);
    }
  });

  it("does not use em or en dashes in the permission language packs", () => {
    for (const bundle of [zhPermissions, enPermissions, jaPermissions, zhInstances, enInstances, jaInstances]) {
      for (const text of collectStrings(bundle)) {
        expect(text).not.toMatch(/[\u2014\u2013]/);
      }
    }
  });

  it("has no hardcoded Chinese in the permission and instance pages", () => {
    for (const page of ["Permissions.tsx", "Instances.tsx"]) {
      expect(readPage(page)).not.toMatch(/[\u4e00-\u9fff]/);
    }
  });

  it("keeps the QQ instance total concurrency off the permission group editor", () => {
    expect(readPage("Permissions.tsx")).not.toContain("instanceConcurrency");
  });
});
