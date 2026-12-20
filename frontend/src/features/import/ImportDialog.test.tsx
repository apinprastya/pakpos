import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { api } from "@/lib/api";
import { normalizeImportResult, normalizeImportSummary } from "@/lib/importModel";
import { useImportStore } from "@/stores/importDialog";
import { importFile } from "./actions";
import { ImportDialog } from "./ImportDialog";

vi.mock("./actions", () => ({ importFile: vi.fn() }));

const preview = normalizeImportSummary({
  kind: "collection",
  name: "Shop API",
  requests: 3,
  folders: 1,
  warnings: [
    { where: "Orders / Create", message: "Scripts use pm.sendRequest." },
    { where: "", message: "Uses dynamic variables Pakpos doesn't have: $randomEmail." },
  ],
});

function setup() {
  useImportStore.getState().openDialog();
  render(<ImportDialog />);
  return userEvent.setup();
}

describe("ImportDialog", () => {
  beforeEach(() => vi.mocked(importFile).mockReset());

  it("previews the chosen file with its warnings, then imports it", async () => {
    vi.mocked(api.pickImportFile).mockResolvedValue("/home/me/shop.postman_collection.json");
    vi.mocked(api.previewImport).mockResolvedValue(preview);
    vi.mocked(importFile).mockResolvedValue(normalizeImportResult({ ...preview, id: "c1" }));
    const user = setup();

    expect(screen.getByRole("button", { name: "Import" })).toBeDisabled();
    await user.click(screen.getByRole("button", { name: "Choose file…" }));

    expect(await screen.findByText('New collection "Shop API"')).toBeInTheDocument();
    expect(screen.getByText("3 requests in 1 folder")).toBeInTheDocument();
    expect(screen.getByText("shop.postman_collection.json")).toBeInTheDocument();
    expect(api.previewImport).toHaveBeenCalledWith("/home/me/shop.postman_collection.json", {
      guessSecrets: true,
      serverEnvironments: false,
    });
    const warnings = screen.getByRole("list", { name: "Warnings" });
    expect(warnings).toHaveTextContent("Orders / Create: Scripts use pm.sendRequest.");
    expect(warnings).toHaveTextContent("$randomEmail");
    expect(screen.getByText("2 things to check")).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Import" }));
    expect(importFile).toHaveBeenCalledWith(
      "/home/me/shop.postman_collection.json",
      { guessSecrets: true, serverEnvironments: false },
      preview,
    );
    await waitFor(() => expect(useImportStore.getState().open).toBe(false));
  });

  it("previews again when the secrets option changes", async () => {
    vi.mocked(api.pickImportFile).mockResolvedValue("/e.json");
    vi.mocked(api.previewImport).mockResolvedValue(
      normalizeImportSummary({
        kind: "environment",
        name: "Dev",
        variables: 2,
        warnings: [{ where: "", message: "One" }],
      }),
    );
    const user = setup();
    await user.click(screen.getByRole("button", { name: "Choose file…" }));
    await screen.findByText('New environment "Dev"');
    expect(screen.getByText("1 thing to check")).toBeInTheDocument();

    await user.click(screen.getByRole("checkbox", { name: "Keep credentials in the secret store" }));
    await waitFor(() =>
      expect(api.previewImport).toHaveBeenLastCalledWith("/e.json", {
        guessSecrets: false,
        serverEnvironments: false,
      }),
    );
    expect(useImportStore.getState().guessSecrets).toBe(false);
  });

  it("previews an OpenAPI definition with its version and the per-server environments option", async () => {
    const spec = {
      kind: "collection",
      name: "Shop (v2)",
      source: "openapi",
      version: "OpenAPI 3.1.0",
      requests: 4,
    };
    vi.mocked(api.pickImportFile).mockResolvedValue("/specs/shop.yaml");
    vi.mocked(api.previewImport).mockImplementation(async (_path, opts) =>
      normalizeImportSummary({
        ...spec,
        servers: 2,
        environments: opts.serverEnvironments ? ["Shop (v2) · Production", "Shop (v2) · Staging"] : [],
      }),
    );
    const user = setup();
    await user.click(screen.getByRole("button", { name: "Choose file…" }));

    expect(await screen.findByText("From OpenAPI 3.1.0")).toBeInTheDocument();
    expect(
      screen.queryByRole("checkbox", { name: "Keep credentials in the secret store" }),
    ).not.toBeInTheDocument();
    const envs = screen.getByRole("checkbox", { name: "Create an environment per server" });
    expect(screen.getByText(/The definition lists 2 servers/)).toBeInTheDocument();

    await user.click(envs);
    expect(await screen.findByText("Shop (v2) · Production, Shop (v2) · Staging")).toBeInTheDocument();
    expect(screen.getByText("4 requests, 2 environments")).toBeInTheDocument();
    expect(api.previewImport).toHaveBeenLastCalledWith("/specs/shop.yaml", {
      guessSecrets: true,
      serverEnvironments: true,
    });
    expect(useImportStore.getState().serverEnvironments).toBe(true);
  });

  it("hides the environments option for a definition with one server", async () => {
    vi.mocked(api.pickImportFile).mockResolvedValue("/one.json");
    vi.mocked(api.previewImport).mockResolvedValue(
      normalizeImportSummary({
        kind: "collection",
        name: "One",
        source: "openapi",
        servers: 1,
        environments: ["Solo"],
      }),
    );
    const user = setup();
    await user.click(screen.getByRole("button", { name: "Choose file…" }));
    expect(await screen.findByText(/New environment:/)).toHaveTextContent("New environment: Solo");
    expect(
      screen.queryByRole("checkbox", { name: "Create an environment per server" }),
    ).not.toBeInTheDocument();
  });

  it("shows replaced globals", async () => {
    vi.mocked(api.pickImportFile).mockResolvedValue("/g.json");
    vi.mocked(api.previewImport).mockResolvedValue(
      normalizeImportSummary({ kind: "globals", variables: 2, replaced: ["host", "port"] }),
    );
    const user = setup();
    await user.click(screen.getByRole("button", { name: "Choose file…" }));
    expect(await screen.findByText("host, port")).toBeInTheDocument();
    expect(screen.getByText(/Replaces existing globals/)).toBeInTheDocument();
  });

  it("shows why a file can't be read and lets the user choose another", async () => {
    vi.mocked(api.pickImportFile).mockResolvedValueOnce("/bad.json").mockResolvedValueOnce("/bad.json");
    vi.mocked(api.previewImport)
      .mockRejectedValueOnce(new Error("This file isn't valid JSON."))
      .mockResolvedValueOnce(preview);
    const user = setup();
    await user.click(screen.getByRole("button", { name: "Choose file…" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("This file isn't valid JSON.");
    expect(screen.getByRole("button", { name: "Import" })).toBeDisabled();

    // The same file again (fixed on disk) is read again.
    await user.click(screen.getByRole("button", { name: "Choose another file" }));
    expect(await screen.findByText('New collection "Shop API"')).toBeInTheDocument();
    expect(api.previewImport).toHaveBeenCalledTimes(2);
  });

  it("does nothing when the file dialog is cancelled, and reports a failing dialog", async () => {
    vi.mocked(api.pickImportFile).mockResolvedValueOnce("").mockRejectedValueOnce(new Error("dialog failed"));
    const user = setup();
    await user.click(screen.getByRole("button", { name: "Choose file…" }));
    expect(api.previewImport).not.toHaveBeenCalled();
    expect(screen.getByRole("button", { name: "Choose file…" })).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Choose file…" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("dialog failed");
  });

  it("keeps the dialog open with the error when the import fails or the store stays locked", async () => {
    vi.mocked(api.pickImportFile).mockResolvedValue("/x.json");
    vi.mocked(api.previewImport).mockResolvedValue(preview);
    vi.mocked(importFile)
      .mockResolvedValueOnce(null)
      .mockRejectedValueOnce(new Error("Couldn't write the collection."));
    const user = setup();
    await user.click(screen.getByRole("button", { name: "Choose file…" }));
    await screen.findByText('New collection "Shop API"');

    await user.click(screen.getByRole("button", { name: "Import" }));
    await waitFor(() => expect(screen.getByRole("button", { name: "Import" })).toBeEnabled());
    expect(useImportStore.getState().open).toBe(true);

    await user.click(screen.getByRole("button", { name: "Import" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("Couldn't write the collection.");
    expect(useImportStore.getState().open).toBe(true);
  });

  it("shows progress while importing and closes on Cancel", async () => {
    vi.mocked(api.pickImportFile).mockResolvedValue("/x.json");
    vi.mocked(api.previewImport).mockResolvedValue(preview);
    let finish: (v: null) => void = () => {};
    vi.mocked(importFile).mockReturnValue(new Promise((r) => (finish = r)));
    const user = setup();
    await user.click(screen.getByRole("button", { name: "Choose file…" }));
    await screen.findByText('New collection "Shop API"');
    await user.click(screen.getByRole("button", { name: "Import" }));
    expect(screen.getByRole("button", { name: "Importing…" })).toBeDisabled();
    expect(screen.getByRole("button", { name: "Choose another file" })).toBeDisabled();
    finish(null);
    await waitFor(() => expect(screen.getByRole("button", { name: "Import" })).toBeEnabled());

    await user.click(screen.getByRole("button", { name: "Cancel" }));
    expect(useImportStore.getState().open).toBe(false);
  });
});
