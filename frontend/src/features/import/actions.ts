import { toast } from "sonner";
import { api } from "@/lib/api";
import { describeImport, type ImportOptions, type ImportResult, type ImportSummary } from "@/lib/importModel";
import { useEnvironmentsStore } from "@/stores/environments";
import { useSecretsStore } from "@/stores/secrets";
import { useTreeStore } from "@/stores/tree";
import { useWorkspaceStore } from "@/stores/workspace";

/**
 * Imports a Postman export or an OpenAPI definition that was previewed as
 * `preview`, then shows what it added: a collection is revealed in the
 * sidebar (and the environments made with it are loaded), an environment or
 * the globals open in a tab. Resolves with the result, or null when the user
 * didn't unlock the secret store the import needs. Rejects with Go's
 * message when the import fails (nothing is left half-imported).
 */
export async function importFile(
  path: string,
  opts: ImportOptions,
  preview: ImportSummary,
): Promise<ImportResult | null> {
  if (preview.secretValues && !(await useSecretsStore.getState().ensureReady())) return null;
  const res = await api.importFile(path, opts);
  toast.success(`Imported "${res.name}"`, { description: describeImport(res) });
  const envs = useEnvironmentsStore.getState();
  if (res.kind === "collection") {
    await useWorkspaceStore.getState().refresh();
    useTreeStore.getState().revealInTree(res.id, { show: true });
    if (res.environments.length > 0) {
      await envs.load();
      envs.touch();
    }
    return res;
  }
  await envs.load();
  envs.touch();
  if (res.kind === "environment") envs.open(res.id);
  else envs.openGlobals();
  return res;
}
