// @vitest-environment node
import { build } from "vite";
import { describe, expect, it } from "vitest";

describe("production page loading boundary", () => {
  it("keeps login and overview eager, with protected routes and their dedicated panels outside the static entry graph", async () => {
    const result = await build({
      configFile: "vite.config.ts",
      logLevel: "warn",
      mode: "production",
      build: { write: false },
    });
    if (Array.isArray(result) || !("output" in result))
      throw new Error("expected one browser build");
    const chunks = result.output.filter((item) => item.type === "chunk");
    const entries = chunks.filter((item) => item.isEntry);
    expect(entries).not.toHaveLength(0);
    const chunksByFile = new Map(chunks.map((item) => [item.fileName, item]));
    const staticFiles = new Set<string>();
    const visit = (fileName: string): void => {
      if (staticFiles.has(fileName)) return;
      staticFiles.add(fileName);
      chunksByFile.get(fileName)?.imports.forEach(visit);
    };
    entries.forEach((entry) => visit(entry.fileName));

    function renderedFiles(component: string): string[] {
      const suffix = `/src/${component}.vue`;
      return chunks
        .filter((chunk) =>
          Object.entries(chunk.modules).some(
            ([id, module]) =>
              module.renderedLength > 0 && id.split("?")[0].endsWith(suffix),
          ),
        )
        .map((chunk) => chunk.fileName);
    }

    for (const page of ["LoginPage", "OverviewPage"]) {
      expect(
        renderedFiles(`pages/${page}`).some((name) => staticFiles.has(name)),
        page,
      ).toBe(true);
    }
    const protectedPages = {
      OperationsPage: [],
      AuditPage: [],
      CallbacksPage: [],
      AdminGovernancePage: [
        "AdminAuditLogPanel",
        "AdminBanPanel",
        "AdminRolePanel",
      ],
      CompliancePage: ["AuditAnchorsPanel", "ComplianceCommandDialog"],
      ReplaysPage: [
        "ProjectionReplayPanel",
        "ReplayCommandEditor",
        "ReplayConfirmationDialog",
        "ReplayDetailsPanel",
        "ReplayResult",
      ],
    };
    for (const [page, panels] of Object.entries(protectedPages)) {
      const facade = chunks.find(
        (chunk) =>
          chunk.isDynamicEntry &&
          chunk.facadeModuleId?.endsWith(`/src/pages/${page}.vue`),
      );
      expect(facade, page).toBeDefined();
      expect(staticFiles.has(facade!.fileName), page).toBe(false);
      expect(
        chunks.some((chunk) => chunk.dynamicImports.includes(facade!.fileName)),
        page,
      ).toBe(true);
      for (const component of [
        `pages/${page}`,
        ...panels.map((panel) => `components/${panel}`),
      ]) {
        const files = renderedFiles(component);
        expect(files, component).not.toHaveLength(0);
        expect(
          files.some((name) => staticFiles.has(name)),
          component,
        ).toBe(false);
      }
    }
  }, 30_000);
});
