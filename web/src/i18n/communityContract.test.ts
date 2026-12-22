import { readFileSync, readdirSync, statSync } from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { describe, expect, it } from "vitest";
import zhCommunity from "./zh-CN/community";
import enCommunity from "./en-US/community";
import jaCommunity from "./ja-JP/community";
import zhTickets from "./zh-CN/tickets";
import enTickets from "./en-US/tickets";
import jaTickets from "./ja-JP/tickets";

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

const srcRoot = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..");

function walk(dir: string, acc: string[] = []): string[] {
  for (const name of readdirSync(dir)) {
    const full = path.join(dir, name);
    if (statSync(full).isDirectory()) walk(full, acc);
    else acc.push(full);
  }
  return acc;
}

function readSrc(rel: string): string {
  return readFileSync(path.join(srcRoot, rel), "utf8");
}

function communitySourceFiles(): string[] {
  const files: string[] = [];
  for (const dir of ["pages", "components/community", "components/tickets", "api", "lib"]) {
    for (const full of walk(path.join(srcRoot, dir))) {
      const rel = path.relative(srcRoot, full).replace(/\\/g, "/");
      if (rel.includes(".test.")) continue;
      if (rel.startsWith("api/") && !/^api\/(community|communityTypes|portal|tickets)\.ts$/.test(rel)) continue;
      if (rel.startsWith("lib/") && !/^lib\/(community|markdown)[^/]*\.(ts|tsx)$/.test(rel)) continue;
      if (rel.startsWith("pages/") && !/^pages\/Community[^/]*\.tsx$/.test(rel)) continue;
      if (rel.startsWith("components/") && !/^components\/(community|tickets)\//.test(rel)) continue;
      files.push(rel);
    }
  }
  return files;
}

describe("community and tickets i18n contract", () => {
  it("keeps the community language packs structurally identical", () => {
    const zh = keyPaths(zhCommunity);
    expect(keyPaths(enCommunity)).toEqual(zh);
    expect(keyPaths(jaCommunity)).toEqual(zh);
    for (const key of [
      "nav.title",
      "tabs.tickets",
      "auth.guestHint",
      "posts.private",
      "profile.guestReadOnly",
      "notifications.types.ticket",
      "announcements.newBanner",
      "status.offline",
    ]) {
      expect(zh).toContain(key);
    }
  });

  it("keeps the tickets language packs structurally identical", () => {
    const zh = keyPaths(zhTickets);
    expect(keyPaths(enTickets)).toEqual(zh);
    expect(keyPaths(jaTickets)).toEqual(zh);
    for (const key of [
      "title",
      "newTicket",
      "filter.all",
      "status.replied",
      "categories.compatibility",
      "form.contact",
      "form.diagnostics",
      "form.diagnosticsHint",
      "form.preview",
      "thread.replies",
      "thread.noReplies",
    ]) {
      expect(zh).toContain(key);
    }
  });

  it("uses the unified ticket name and never the old one", () => {
    expect(zhTickets.title).toBe("工单反馈");
    for (const bundle of [zhCommunity, enCommunity, jaCommunity, zhTickets, enTickets, jaTickets]) {
      expect(JSON.stringify(bundle)).not.toContain("问题反馈");
    }
    for (const rel of communitySourceFiles()) {
      expect(readSrc(rel)).not.toContain("问题反馈");
    }
  });

  it("avoids em and en dashes in the community and tickets bundles", () => {
    for (const bundle of [zhCommunity, enCommunity, jaCommunity, zhTickets, enTickets, jaTickets]) {
      for (const text of collectStrings(bundle)) {
        expect(text).not.toMatch(/[\u2014\u2013]/);
      }
    }
  });

  it("has no hardcoded Chinese or server addresses in community/ticket sources", () => {
    for (const rel of communitySourceFiles()) {
      const source = readSrc(rel);
      expect(source, rel).not.toMatch(/[\u4e00-\u9fff]/);
      expect(source, rel).not.toMatch(/bf\.loyan\.me|:38443|\b(?:\d{1,3}\.){3}\d{1,3}\b/);
    }
    expect(communitySourceFiles().length).toBeGreaterThan(10);
  });

  it("keeps community imports out of core pages and API modules", () => {
    const dashboard = readSrc("pages/Dashboard.tsx");
    expect(dashboard).not.toMatch(/@\/api\/community|@\/api\/tickets|@\/lib\/community/);
    expect((dashboard.match(/components\/community\/[A-Za-z]+/g) ?? []).length).toBeLessThanOrEqual(1);

    const sidebar = readSrc("components/layout/Sidebar.tsx");
    expect(sidebar).not.toMatch(/@\/api\/community|@\/api\/tickets|@\/lib\/community/);
    expect((sidebar.match(/components\/community\/[A-Za-z]+/g) ?? []).length).toBe(1);

    const app = readSrc("App.tsx");
    expect(app).not.toMatch(/@\/api\/community|@\/api\/tickets|@\/lib\/community/);
    expect((app.match(/pages\/Community/g) ?? []).length).toBe(2);

    for (const rel of ["api/client.ts", "api/types.ts"]) {
      expect(readSrc(rel)).not.toMatch(/community|ticket/i);
    }

    for (const full of walk(path.join(srcRoot, "pages"))) {
      const rel = path.relative(srcRoot, full).replace(/\\/g, "/");
      if (rel.includes(".test.") || rel.startsWith("pages/Community") || rel === "pages/Dashboard.tsx") continue;
      expect(readSrc(rel), rel).not.toMatch(/components\/community|components\/tickets|@\/api\/community|@\/api\/tickets/);
    }
    for (const full of walk(path.join(srcRoot, "components/layout"))) {
      const rel = path.relative(srcRoot, full).replace(/\\/g, "/");
      if (rel.endsWith("Sidebar.tsx")) continue;
      expect(readSrc(rel), rel).not.toMatch(/components\/community|components\/tickets|@\/api\/community|@\/api\/tickets/);
    }
  });
});
