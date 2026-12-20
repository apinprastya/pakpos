import { create } from "zustand";

interface ImportDialogState {
  /** The import dialog (Postman exports and OpenAPI definitions) is open. */
  open: boolean;
  /** Keep variables that look like credentials in the secret store (kept while the app runs). */
  guessSecrets: boolean;
  /** Create one environment per OpenAPI server (kept while the app runs). */
  serverEnvironments: boolean;

  openDialog: () => void;
  close: () => void;
  setGuessSecrets: (on: boolean) => void;
  setServerEnvironments: (on: boolean) => void;
}

export const importDialogInitial = { open: false, guessSecrets: true, serverEnvironments: false };

export const useImportStore = create<ImportDialogState>()((set) => ({
  ...importDialogInitial,
  openDialog: () => set({ open: true }),
  close: () => set({ open: false }),
  setGuessSecrets: (on) => set({ guessSecrets: on }),
  setServerEnvironments: (on) => set({ serverEnvironments: on }),
}));
