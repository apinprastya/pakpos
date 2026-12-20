import { toast } from "sonner";
import { api } from "@/lib/api";
import { normalizeImportResult, normalizeImportSummary } from "@/lib/importModel";
import { useEnvironmentsStore } from "@/stores/environments";
import { useSecretsStore } from "@/stores/secrets";
import { useTreeStore } from "@/stores/tree";
import { useWorkspaceStore } from "@/stores/workspace";
import { importFile } from "./actions";

vi.mock("sonner", async (orig) => {
  const actual = await orig<typeof import("sonner")>();
  return { ...actual, toast: { success: vi.fn(), error: vi.fn() } };
});

const preview = normalizeImportSummary({ kind: "collection", name: "Shop", requests: 2 });

describe("importFile", () => {
  beforeEach(() => vi.mocked(toast.success).mockClear());

  it("imports a collection, refreshes the tree and reveals it", async () => {
    vi.mocked(api.importFile).mockResolvedValue(normalizeImportResult({ ...preview, id: "c1" }));
    const refresh = vi.spyOn(useWorkspaceStore.getState(), "refresh").mockResolvedValue();
    const reveal = vi.spyOn(useTreeStore.getState(), "revealInTree").mockReturnValue(true);

    const res = await importFile("/x.json", { guessSecrets: true, serverEnvironments: false }, preview);

    expect(res?.id).toBe("c1");
    expect(api.importFile).toHaveBeenCalledWith("/x.json", { guessSecrets: true, serverEnvironments: false });
    expect(refresh).toHaveBeenCalled();
    expect(reveal).toHaveBeenCalledWith("c1", { show: true });
    expect(toast.success).toHaveBeenCalledWith('Imported "Shop"', { description: "2 requests" });
  });

  it("loads the environments made with an OpenAPI collection", async () => {
    vi.mocked(api.importFile).mockResolvedValue(
      normalizeImportResult({
        ...preview,
        source: "openapi",
        id: "c2",
        environments: ["Shop · Prod", "Shop · Dev"],
      }),
    );
    vi.spyOn(useWorkspaceStore.getState(), "refresh").mockResolvedValue();
    vi.spyOn(useTreeStore.getState(), "revealInTree").mockReturnValue(true);
    const envs = useEnvironmentsStore.getState();
    const load = vi.spyOn(envs, "load").mockResolvedValue();
    const touch = vi.spyOn(envs, "touch").mockImplementation(() => {});
    const open = vi.spyOn(envs, "open");

    await importFile("/x.yaml", { guessSecrets: true, serverEnvironments: true }, preview);

    expect(load).toHaveBeenCalled();
    expect(touch).toHaveBeenCalled();
    expect(open).not.toHaveBeenCalled();
    expect(toast.success).toHaveBeenCalledWith('Imported "Shop"', {
      description: "2 requests, 2 environments",
    });
  });

  it("opens an imported environment", async () => {
    vi.mocked(api.importFile).mockResolvedValue(
      normalizeImportResult({ kind: "environment", name: "Dev", id: "e1", variables: 2 }),
    );
    const envs = useEnvironmentsStore.getState();
    const load = vi.spyOn(envs, "load").mockResolvedValue();
    const touch = vi.spyOn(envs, "touch").mockImplementation(() => {});
    const open = vi.spyOn(envs, "open").mockImplementation(() => {});

    await importFile(
      "/e.json",
      { guessSecrets: false, serverEnvironments: false },
      normalizeImportSummary({ kind: "environment" }),
    );

    expect(load).toHaveBeenCalled();
    expect(touch).toHaveBeenCalled();
    expect(open).toHaveBeenCalledWith("e1");
  });

  it("opens the globals after merging them", async () => {
    vi.mocked(api.importFile).mockResolvedValue(normalizeImportResult({ kind: "globals", name: "Globals" }));
    const envs = useEnvironmentsStore.getState();
    vi.spyOn(envs, "load").mockResolvedValue();
    const openGlobals = vi.spyOn(envs, "openGlobals").mockImplementation(() => {});

    await importFile(
      "/g.json",
      { guessSecrets: false, serverEnvironments: false },
      normalizeImportSummary({ kind: "globals" }),
    );

    expect(openGlobals).toHaveBeenCalled();
  });

  it("asks for the secret store first and stops when it isn't unlocked", async () => {
    const ensure = vi.spyOn(useSecretsStore.getState(), "ensureReady").mockResolvedValue(false);
    const withSecrets = { ...preview, secretValues: true };

    expect(
      await importFile("/x.json", { guessSecrets: true, serverEnvironments: false }, withSecrets),
    ).toBeNull();
    expect(ensure).toHaveBeenCalled();
    expect(api.importFile).not.toHaveBeenCalled();

    ensure.mockResolvedValue(true);
    vi.mocked(api.importFile).mockResolvedValue(normalizeImportResult({ ...preview, id: "c2" }));
    vi.spyOn(useWorkspaceStore.getState(), "refresh").mockResolvedValue();
    expect(
      (await importFile("/x.json", { guessSecrets: true, serverEnvironments: false }, withSecrets))?.id,
    ).toBe("c2");
  });

  it("rejects with Go's message", async () => {
    vi.mocked(api.importFile).mockRejectedValue(new Error("The secret store is locked."));
    await expect(
      importFile("/x.json", { guessSecrets: true, serverEnvironments: false }, preview),
    ).rejects.toThrow("locked");
    expect(toast.success).not.toHaveBeenCalled();
  });
});
