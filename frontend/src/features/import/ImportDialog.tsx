import { useCallback, useEffect, useState } from "react";
import { FileUp, TriangleAlert } from "lucide-react";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { api } from "@/lib/api";
import { errorMessage } from "@/lib/errors";
import { describeImport, importTarget, type ImportSummary, type ImportWarning } from "@/lib/importModel";
import { useImportStore } from "@/stores/importDialog";
import { importFile } from "./actions";

type Step =
  | { state: "choose" }
  | { state: "loading"; path: string }
  | { state: "error"; path: string; message: string }
  | { state: "preview"; path: string; summary: ImportSummary; importing: boolean; importError?: string };

/**
 * "Import": choose a Postman export or an OpenAPI (Swagger) definition, check
 * what it adds, import it. Go detects the format from the file's content.
 */
export function ImportDialog() {
  const open = useImportStore((s) => s.open);
  return (
    <Dialog open={open} onOpenChange={(o) => !o && useImportStore.getState().close()}>
      {open && <ImportBody />}
    </Dialog>
  );
}

function fileName(path: string): string {
  return path.split(/[\\/]/).pop() || path;
}

function ImportBody() {
  const [step, setStep] = useState<Step>({ state: "choose" });
  // Bumped on every pick, so choosing the same file again reads it again.
  const [pick, setPick] = useState(0);
  const guessSecrets = useImportStore((s) => s.guessSecrets);
  const serverEnvironments = useImportStore((s) => s.serverEnvironments);
  const path = step.state === "choose" ? "" : step.path;

  // Preview the chosen file, again whenever an option changes.
  useEffect(() => {
    if (!path) return;
    let current = true;
    api.previewImport(path, { guessSecrets, serverEnvironments }).then(
      (summary) => current && setStep({ state: "preview", path, summary, importing: false }),
      (e: unknown) => current && setStep({ state: "error", path, message: errorMessage(e) }),
    );
    return () => {
      current = false;
    };
  }, [path, guessSecrets, serverEnvironments, pick]);

  const choose = useCallback(async () => {
    try {
      const picked = await api.pickImportFile();
      if (!picked) return;
      setStep({ state: "loading", path: picked });
      setPick((n) => n + 1);
    } catch (e) {
      setStep({ state: "error", path: "", message: errorMessage(e) });
    }
  }, []);

  const doImport = async () => {
    if (step.state !== "preview" || step.importing) return;
    const { summary } = step;
    setStep({ ...step, importing: true, importError: undefined });
    try {
      const res = await importFile(path, { guessSecrets, serverEnvironments }, summary);
      if (res) useImportStore.getState().close();
      else setStep({ ...step, importing: false });
    } catch (e) {
      setStep({ ...step, importing: false, importError: errorMessage(e) });
    }
  };

  const importing = step.state === "preview" && step.importing;
  return (
    <DialogContent className="sm:max-w-xl">
      <DialogHeader>
        <DialogTitle>Import</DialogTitle>
        <DialogDescription>
          Choose an OpenAPI or Swagger definition (JSON or YAML), or a file exported from Postman: a
          collection (as Collection v2.1), an environment or your globals.
        </DialogDescription>
      </DialogHeader>

      {path ? (
        <div className="flex min-w-0 items-center gap-2 rounded-md border bg-card px-3 py-2 text-xs">
          <FileUp aria-hidden className="size-4 shrink-0 text-muted-foreground" />
          <span className="min-w-0 flex-1 truncate font-mono" title={path}>
            {fileName(path)}
          </span>
          <Button size="sm" variant="ghost" disabled={importing} onClick={() => void choose()}>
            Choose another file
          </Button>
        </div>
      ) : (
        <div className="flex flex-col items-center gap-3 rounded-md border border-dashed px-4 py-8 text-center">
          <FileUp aria-hidden className="size-6 text-muted-foreground" />
          <Button size="sm" onClick={() => void choose()} autoFocus>
            Choose file…
          </Button>
        </div>
      )}

      {step.state === "loading" && (
        <p className="text-xs text-muted-foreground" aria-live="polite">
          Reading the file…
        </p>
      )}
      {step.state === "error" && <ErrorLine message={step.message} />}
      {step.state === "preview" && (
        <Preview
          summary={step.summary}
          guessSecrets={guessSecrets}
          serverEnvironments={serverEnvironments}
          disabled={step.importing}
          onGuessSecrets={(on) => useImportStore.getState().setGuessSecrets(on)}
          onServerEnvironments={(on) => useImportStore.getState().setServerEnvironments(on)}
        />
      )}
      {step.state === "preview" && step.importError && <ErrorLine message={step.importError} />}

      <DialogFooter>
        <Button variant="outline" onClick={() => useImportStore.getState().close()}>
          Cancel
        </Button>
        <Button disabled={step.state !== "preview" || importing} onClick={() => void doImport()}>
          {importing ? "Importing…" : "Import"}
        </Button>
      </DialogFooter>
    </DialogContent>
  );
}

function ErrorLine({ message }: { message: string }) {
  return (
    <p role="alert" className="flex gap-2 text-xs text-destructive">
      <TriangleAlert aria-hidden className="mt-px size-3.5 shrink-0" />
      {message}
    </p>
  );
}

function Preview({
  summary,
  guessSecrets,
  serverEnvironments,
  disabled,
  onGuessSecrets,
  onServerEnvironments,
}: {
  summary: ImportSummary;
  guessSecrets: boolean;
  serverEnvironments: boolean;
  disabled: boolean;
  onGuessSecrets: (on: boolean) => void;
  onServerEnvironments: (on: boolean) => void;
}) {
  const openapi = summary.source === "openapi";
  return (
    <section aria-label="Preview" aria-live="polite" className="min-w-0 space-y-3 text-xs">
      <div className="space-y-0.5">
        <p className="font-medium">{importTarget(summary)}</p>
        {summary.version && <p className="text-muted-foreground">From {summary.version}</p>}
        <p className="text-muted-foreground">{describeImport(summary)}</p>
        {summary.environments.length > 0 && (
          <p className="text-muted-foreground">
            New {summary.environments.length === 1 ? "environment" : "environments"}:{" "}
            <span className="text-foreground">{summary.environments.join(", ")}</span>
          </p>
        )}
        {summary.replaced.length > 0 && (
          <p className="text-muted-foreground">
            Replaces {summary.replaced.length === 1 ? "an existing global" : "existing globals"}:{" "}
            <span className="font-mono text-foreground">{summary.replaced.join(", ")}</span>
          </p>
        )}
      </div>
      {openapi && summary.servers > 1 && (
        <Option
          id="import-server-environments"
          label="Create an environment per server"
          hint={`The definition lists ${summary.servers} servers. Each becomes an environment with its own baseUrl, so you can switch between them; otherwise baseUrl is the first server.`}
          checked={serverEnvironments}
          disabled={disabled}
          onChange={onServerEnvironments}
        />
      )}
      {!openapi && (
        <Option
          id="import-guess-secrets"
          label="Keep credentials in the secret store"
          hint="Variables named like token, password or apiKey become secret variables, so their values stay out of workspace files. Postman's secret variables always do."
          checked={guessSecrets}
          disabled={disabled}
          onChange={onGuessSecrets}
        />
      )}
      <Warnings warnings={summary.warnings} />
    </section>
  );
}

function Option({
  id,
  label,
  hint,
  checked,
  disabled,
  onChange,
}: {
  id: string;
  label: string;
  hint: string;
  checked: boolean;
  disabled: boolean;
  onChange: (on: boolean) => void;
}) {
  return (
    <div className="flex items-start gap-2">
      <Checkbox
        id={id}
        checked={checked}
        disabled={disabled}
        onCheckedChange={(v) => onChange(v === true)}
        aria-describedby={`${id}-hint`}
        className="mt-0.5"
      />
      <div>
        <label htmlFor={id} className="font-medium">
          {label}
        </label>
        <p id={`${id}-hint`} className="text-muted-foreground">
          {hint}
        </p>
      </div>
    </div>
  );
}

function Warnings({ warnings }: { warnings: ImportWarning[] }) {
  if (warnings.length === 0) return null;
  return (
    <div className="max-h-48 overflow-y-auto rounded-md border px-3 py-2 text-muted-foreground">
      <p className="flex items-center gap-2 font-medium text-foreground">
        <TriangleAlert aria-hidden className="size-3.5 shrink-0 text-status-client" />
        {warnings.length === 1 ? "1 thing to check" : `${warnings.length} things to check`}
      </p>
      <ul aria-label="Warnings" className="mt-1 list-disc space-y-1 pl-5">
        {warnings.map((w, i) => (
          <li key={i}>
            {w.where && <span className="font-medium text-foreground">{w.where}: </span>}
            {w.message}
          </li>
        ))}
      </ul>
    </div>
  );
}
