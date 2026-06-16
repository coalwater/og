package main

import (
	"encoding/json"
	"fmt"
	"io"
	"log"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

var graphRoot string
var fsToken string

func main() {
	graphRoot = os.Getenv("GRAPH_ROOT")
	if graphRoot == "" {
		graphRoot = "/graph"
	}
	var err error
	graphRoot, err = filepath.Abs(graphRoot)
	if err != nil {
		fmt.Fprintf(os.Stderr, "bad GRAPH_ROOT: %v\n", err)
		os.Exit(1)
	}

	fsToken = os.Getenv("FS_TOKEN")
	if fsToken == "" {
		log.Println("WARNING: FS_TOKEN is not set; auth token check is disabled")
	}

	port := os.Getenv("PORT")
	if port == "" {
		port = "7701"
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/_fs/open-dir", tokenMiddleware(handleOpenDir))
	mux.HandleFunc("/_fs/get-files", tokenMiddleware(handleGetFiles))
	mux.HandleFunc("/_fs/readdir", tokenMiddleware(handleReaddir))
	mux.HandleFunc("/_fs/read", tokenMiddleware(handleRead))
	mux.HandleFunc("/_fs/write", tokenMiddleware(handleWrite))
	mux.HandleFunc("/_fs/unlink", tokenMiddleware(handleUnlink))
	mux.HandleFunc("/_fs/mkdir", tokenMiddleware(handleMkdir))
	mux.HandleFunc("/_fs/stat", tokenMiddleware(handleStat))
	mux.HandleFunc("/_fs/rename", tokenMiddleware(handleRename))
	mux.HandleFunc("/_fs/copy", tokenMiddleware(handleCopy))

	fmt.Printf("fs-server listening on :%s, root=%s\n", port, graphRoot)
	if err := http.ListenAndServe(":"+port, mux); err != nil {
		fmt.Fprintf(os.Stderr, "server error: %v\n", err)
		os.Exit(1)
	}
}

// tokenMiddleware checks the X-FS-Token header against FS_TOKEN env var.
// If FS_TOKEN is empty the check is bypassed (backward-compatible).
func tokenMiddleware(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if fsToken != "" && r.Header.Get("X-FS-Token") != fsToken {
			errJSON(w, 401, "unauthorized")
			return
		}
		next(w, r)
	}
}

// safePath resolves a user-supplied relative path within graphRoot.
// Resolves symlinks to prevent symlink-escape traversal.
// Returns an error on path-traversal attempts.
func safePath(rel string) (string, error) {
	if rel == "" {
		return graphRoot, nil
	}
	joined := filepath.Join(graphRoot, filepath.FromSlash(rel))
	abs, err := filepath.Abs(joined)
	if err != nil {
		return "", err
	}
	// Resolve symlinks before prefix check to prevent symlink escape.
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		// Path may not exist yet (e.g. write to a new file). Fall back to
		// resolving the parent and re-appending the file name.
		parent := filepath.Dir(abs)
		resolvedParent, err2 := filepath.EvalSymlinks(parent)
		if err2 != nil {
			// Parent doesn't exist either; use the unresolved abs for the
			// prefix check — the OS will reject anything dangerous on open.
			resolved = abs
		} else {
			resolved = filepath.Join(resolvedParent, filepath.Base(abs))
		}
	}
	if resolved != graphRoot && !strings.HasPrefix(resolved, graphRoot+string(filepath.Separator)) {
		return "", fmt.Errorf("path traversal rejected: %q", rel)
	}
	return abs, nil
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}

func errJSON(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(map[string]string{"error": msg})
}

// FileEntry is one file returned by open-dir / get-files.
type FileEntry struct {
	Path    string `json:"path"`
	Content string `json:"content"`
	Size    int64  `json:"size"`
	Mtime   int64  `json:"mtime"` // Unix ms
}

var skipDirs = map[string]bool{
	".git": true, "node_modules": true, "logseq": true,
}

// textExts is the set of extensions collectFiles will include.
var textExts = map[string]bool{
	".md": true, ".org": true, ".css": true, ".json": true,
	".edn": true, ".js": true, ".txt": true, ".html": true,
	".yaml": true, ".yml": true, ".toml": true,
}

const (
	maxFileBytes      = 5 * 1024 * 1024   // 5 MB per file
	maxCollectFiles   = 10000              // max file count
	maxCollectBytes   = 100 * 1024 * 1024 // 100 MB aggregate
	maxReadBytes      = 5 * 1024 * 1024   // 5 MB for handleRead
	maxBodyBytes      = 20 * 1024 * 1024  // 20 MB request body
)

func collectFiles(root string) ([]FileEntry, error) {
	var files []FileEntry
	var totalBytes int64
	err := filepath.Walk(root, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return nil // skip unreadable entries
		}
		if info.IsDir() {
			// Skip hidden directories (dot-prefix) and configured skipDirs.
			if strings.HasPrefix(info.Name(), ".") {
				return filepath.SkipDir
			}
			if skipDirs[info.Name()] {
				return filepath.SkipDir
			}
			return nil
		}
		// skip dotfiles
		if strings.HasPrefix(info.Name(), ".") {
			return nil
		}
		// skip binary / unknown extensions
		ext := strings.ToLower(filepath.Ext(info.Name()))
		if !textExts[ext] {
			return nil
		}
		if info.Size() > maxFileBytes {
			return nil
		}
		// enforce aggregate limits
		if len(files) >= maxCollectFiles {
			return fmt.Errorf("file count limit reached")
		}
		if totalBytes+info.Size() > maxCollectBytes {
			return fmt.Errorf("aggregate size limit reached")
		}
		rel, _ := filepath.Rel(root, p)
		rel = filepath.ToSlash(rel)
		content, err := os.ReadFile(p)
		if err != nil {
			return nil
		}
		files = append(files, FileEntry{
			Path:    rel,
			Content: string(content),
			Size:    info.Size(),
			Mtime:   info.ModTime().UnixMilli(),
		})
		totalBytes += info.Size()
		return nil
	})
	// Treat limit-reached as a soft stop, not a hard error.
	if err != nil && (strings.Contains(err.Error(), "limit reached")) {
		log.Printf("collectFiles: stopped early: %v", err)
		err = nil
	}
	return files, err
}

func handleOpenDir(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		errJSON(w, 405, "method not allowed")
		return
	}
	root := graphRoot
	if p := r.URL.Query().Get("path"); p != "" {
		var err error
		root, err = safePath(p)
		if err != nil {
			errJSON(w, 400, "invalid path")
			return
		}
	}
	files, err := collectFiles(root)
	if err != nil {
		log.Printf("handleOpenDir: collectFiles error: %v", err)
		errJSON(w, 500, "internal error")
		return
	}
	writeJSON(w, map[string]any{"files": files})
}

func handleGetFiles(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		errJSON(w, 405, "method not allowed")
		return
	}
	root := graphRoot
	if p := r.URL.Query().Get("path"); p != "" {
		var err error
		root, err = safePath(p)
		if err != nil {
			errJSON(w, 400, "invalid path")
			return
		}
	}
	files, err := collectFiles(root)
	if err != nil {
		log.Printf("handleGetFiles: collectFiles error: %v", err)
		errJSON(w, 500, "internal error")
		return
	}
	writeJSON(w, files)
}

func handleReaddir(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		errJSON(w, 405, "method not allowed")
		return
	}
	rel := r.URL.Query().Get("path")
	abs, err := safePath(rel)
	if err != nil {
		errJSON(w, 400, "invalid path")
		return
	}
	var paths []string
	filepath.Walk(abs, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return nil
		}
		if info.IsDir() {
			if strings.HasPrefix(info.Name(), ".") {
				return filepath.SkipDir
			}
			if skipDirs[info.Name()] {
				return filepath.SkipDir
			}
			return nil
		}
		// Use abs (the requested dir) as the Rel base, not graphRoot.
		relPath, _ := filepath.Rel(abs, p)
		paths = append(paths, filepath.ToSlash(relPath))
		return nil
	})
	writeJSON(w, map[string]any{"paths": paths})
}

func handleRead(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		errJSON(w, 405, "method not allowed")
		return
	}
	rel := r.URL.Query().Get("path")
	abs, err := safePath(rel)
	if err != nil {
		errJSON(w, 400, "invalid path")
		return
	}
	info, err := os.Stat(abs)
	if err != nil {
		errJSON(w, 404, "not found")
		return
	}
	if info.Size() > maxReadBytes {
		errJSON(w, 413, "file too large")
		return
	}
	content, err := os.ReadFile(abs)
	if err != nil {
		log.Printf("handleRead: ReadFile %q: %v", abs, err)
		errJSON(w, 500, "internal error")
		return
	}
	ext := strings.ToLower(filepath.Ext(abs))
	ct := mime.TypeByExtension(ext)
	if ct == "" {
		ct = "application/octet-stream"
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Write(content)
}

func handleWrite(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		errJSON(w, 405, "method not allowed")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
	var body struct {
		Path    string `json:"path"`
		Content string `json:"content"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		errJSON(w, 400, "bad request")
		return
	}
	abs, err := safePath(body.Path)
	if err != nil {
		errJSON(w, 400, "invalid path")
		return
	}
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		log.Printf("handleWrite: MkdirAll %q: %v", abs, err)
		errJSON(w, 500, "internal error")
		return
	}
	if err := os.WriteFile(abs, []byte(body.Content), 0o644); err != nil {
		log.Printf("handleWrite: WriteFile %q: %v", abs, err)
		errJSON(w, 500, "internal error")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func handleUnlink(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodDelete {
		errJSON(w, 405, "method not allowed")
		return
	}
	rel := r.URL.Query().Get("path")
	abs, err := safePath(rel)
	if err != nil {
		errJSON(w, 400, "invalid path")
		return
	}
	info, err := os.Stat(abs)
	if err != nil {
		errJSON(w, 404, "not found")
		return
	}
	if info.IsDir() {
		errJSON(w, 400, "path is a directory")
		return
	}
	if err := os.Remove(abs); err != nil {
		log.Printf("handleUnlink: Remove %q: %v", abs, err)
		errJSON(w, 500, "internal error")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func handleMkdir(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		errJSON(w, 405, "method not allowed")
		return
	}
	rel := r.URL.Query().Get("path")
	abs, err := safePath(rel)
	if err != nil {
		errJSON(w, 400, "invalid path")
		return
	}
	var mkErr error
	if r.URL.Query().Get("recur") == "true" {
		mkErr = os.MkdirAll(abs, 0o755)
	} else {
		mkErr = os.Mkdir(abs, 0o755)
	}
	if mkErr != nil && !os.IsExist(mkErr) {
		log.Printf("handleMkdir: %q: %v", abs, mkErr)
		errJSON(w, 500, "internal error")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func handleStat(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		errJSON(w, 405, "method not allowed")
		return
	}
	rel := r.URL.Query().Get("path")
	abs, err := safePath(rel)
	if err != nil {
		errJSON(w, 400, "invalid path")
		return
	}
	info, err := os.Stat(abs)
	if err != nil {
		errJSON(w, 404, "not found")
		return
	}
	typ := "file"
	if info.IsDir() {
		typ = "directory"
	}
	writeJSON(w, map[string]any{
		"type":  typ,
		"size":  info.Size(),
		"mtime": info.ModTime().UnixMilli(),
	})
}

func handleRename(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		errJSON(w, 405, "method not allowed")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
	var body struct {
		OldPath string `json:"old-path"`
		NewPath string `json:"new-path"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		errJSON(w, 400, "bad request")
		return
	}
	oldAbs, err := safePath(body.OldPath)
	if err != nil {
		errJSON(w, 400, "invalid old-path")
		return
	}
	newAbs, err := safePath(body.NewPath)
	if err != nil {
		errJSON(w, 400, "invalid new-path")
		return
	}
	if err := os.MkdirAll(filepath.Dir(newAbs), 0o755); err != nil {
		log.Printf("handleRename: MkdirAll %q: %v", newAbs, err)
		errJSON(w, 500, "internal error")
		return
	}
	if err := os.Rename(oldAbs, newAbs); err != nil {
		log.Printf("handleRename: Rename %q -> %q: %v", oldAbs, newAbs, err)
		errJSON(w, 500, "internal error")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func handleCopy(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		errJSON(w, 405, "method not allowed")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
	var body struct {
		OldPath string `json:"old-path"`
		NewPath string `json:"new-path"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		errJSON(w, 400, "bad request")
		return
	}
	oldAbs, err := safePath(body.OldPath)
	if err != nil {
		errJSON(w, 400, "invalid old-path")
		return
	}
	newAbs, err := safePath(body.NewPath)
	if err != nil {
		errJSON(w, 400, "invalid new-path")
		return
	}
	src, err := os.Open(oldAbs)
	if err != nil {
		log.Printf("handleCopy: Open src %q: %v", oldAbs, err)
		errJSON(w, 500, "internal error")
		return
	}
	defer src.Close()

	if err := os.MkdirAll(filepath.Dir(newAbs), 0o755); err != nil {
		log.Printf("handleCopy: MkdirAll %q: %v", newAbs, err)
		errJSON(w, 500, "internal error")
		return
	}

	// Write to a temp file in the same directory, then atomically rename.
	tmp, err := os.CreateTemp(filepath.Dir(newAbs), ".fscopy-*")
	if err != nil {
		log.Printf("handleCopy: CreateTemp: %v", err)
		errJSON(w, 500, "internal error")
		return
	}
	tmpName := tmp.Name()
	// Cleanup on failure.
	success := false
	defer func() {
		if !success {
			os.Remove(tmpName)
		}
	}()

	if _, err := io.Copy(tmp, src); err != nil {
		tmp.Close()
		log.Printf("handleCopy: io.Copy: %v", err)
		errJSON(w, 500, "internal error")
		return
	}
	if err := tmp.Close(); err != nil {
		log.Printf("handleCopy: Close tmp: %v", err)
		errJSON(w, 500, "internal error")
		return
	}
	if err := os.Rename(tmpName, newAbs); err != nil {
		log.Printf("handleCopy: Rename tmp -> dst: %v", err)
		errJSON(w, 500, "internal error")
		return
	}
	success = true
	w.WriteHeader(http.StatusNoContent)
}
