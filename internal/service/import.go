package service

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"pakpos/internal/core/openapi"
	"pakpos/internal/core/postman"
	"pakpos/internal/importer"
	"pakpos/internal/secrets"
)

// ImportOptions control an import.
type ImportOptions struct {
	// GuessSecrets keeps the values of variables whose names look like
	// credentials (token, password, apiKey...) in the secret store.
	GuessSecrets bool `json:"guessSecrets"`
	// ServerEnvironments creates one environment per server of an OpenAPI
	// definition that lists several.
	ServerEnvironments bool `json:"serverEnvironments"`
}

// MsgNotImportable is the error for a file that is neither a Postman
// export nor an OpenAPI or Swagger definition.
const MsgNotImportable = "This file isn't a Postman export or an OpenAPI (Swagger) definition. Choose a Postman collection, environment or globals export, or an OpenAPI definition in JSON or YAML."

// ImportService imports files from other tools into the open workspace:
// Postman exports (collections, environments and globals) and OpenAPI 3.x
// or Swagger 2.0 definitions (as collections). The format is detected from
// the file's content.
type ImportService struct{ c *Core }

// NewImportService creates the service.
func NewImportService(c *Core) *ImportService { return &ImportService{c: c} }

// PickFile asks for a file to import. It returns "" when the user cancels.
func (s *ImportService) PickFile() (string, error) {
	return s.c.dialogs.PickFile("Choose a Postman export or an OpenAPI definition (.json, .yaml)")
}

// Preview reads a file and says what importing it adds, with what won't
// work as it did in the other tool. Nothing is written.
func (s *ImportService) Preview(path string, opts ImportOptions) (importer.Summary, error) {
	ws, err := s.c.workspace()
	if err != nil {
		return importer.Summary{}, err
	}
	f, err := readImport(path, opts)
	if err != nil {
		return importer.Summary{}, err
	}
	return importer.Summarize(f, ws), nil
}

// Import imports a file into the open workspace: a collection (with its
// server environments, when asked for) or an environment is added, globals
// are merged (imported values win). Secret values go to the secret store;
// a locked store refuses the import before anything is left behind.
func (s *ImportService) Import(path string, opts ImportOptions) (importer.Result, error) {
	_, sess, err := s.c.openSession()
	if err != nil {
		return importer.Result{}, err
	}
	f, err := readImport(path, opts)
	if err != nil {
		return importer.Result{}, err
	}
	res, err := importer.Write(sess, f)
	if err != nil {
		return importer.Result{}, secrets.Explain(err)
	}
	return res, nil
}

func readImport(path string, opts ImportOptions) (postman.File, error) {
	name := filepath.Base(path)
	fh, err := os.Open(path) //nolint:gosec // a file the user picked to import
	if err != nil {
		return postman.File{}, &userError{msg: fmt.Sprintf("Couldn't open %s. Check that the file still exists.", name), err: err}
	}
	defer func() { _ = fh.Close() }()
	data, err := io.ReadAll(io.LimitReader(fh, postman.MaxFileSize+1))
	if err != nil {
		return postman.File{}, &userError{msg: fmt.Sprintf("Couldn't read %s: %v", name, err), err: err}
	}
	return parseImport(data, opts)
}

// parseImport reads an OpenAPI definition when the content looks like one,
// a Postman export when it is JSON, and refuses anything else.
func parseImport(data []byte, opts ImportOptions) (postman.File, error) {
	if openapi.Detect(data) {
		f, err := openapi.Parse(data, openapi.Options{GuessSecrets: opts.GuessSecrets, ServerEnvironments: opts.ServerEnvironments})
		if err != nil {
			return postman.File{}, &userError{msg: openapi.Message(err), err: err}
		}
		return f, nil
	}
	trimmed := bytes.TrimLeft(bytes.TrimPrefix(data, []byte("\xef\xbb\xbf")), " \t\r\n")
	if len(data) <= postman.MaxFileSize && (len(trimmed) == 0 || trimmed[0] != '{') {
		return postman.File{}, &userError{msg: MsgNotImportable, err: errors.New("not importable")}
	}
	f, err := postman.Parse(data, postman.Options{GuessSecrets: opts.GuessSecrets})
	if err != nil {
		msg := postman.Message(err)
		if errors.Is(err, postman.ErrNotPostman) {
			msg = MsgNotImportable
		}
		return postman.File{}, &userError{msg: msg, err: err}
	}
	return f, nil
}
