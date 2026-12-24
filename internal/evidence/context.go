package evidence

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
)

// InputSHA256 is the SHA-256 of a run's input: the command, its arguments and
// the working directory. Environment values are left out: they can hold secrets,
// and the pack must not become a way to confirm a guessed secret.
func InputSHA256(command string, args []string, workingDir string) string {
	if args == nil {
		args = []string{}
	}
	raw, err := json.Marshal(struct {
		Command    string   `json:"command"`
		Args       []string `json:"args"`
		WorkingDir string   `json:"working_dir"`
	}{command, args, workingDir})
	if err != nil {
		// The fields are plain strings; Marshal does not fail on them.
		panic(err)
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// FilesSHA256 is the SHA-256 of a workspace listing: one line per file,
// "path size sha256" or "path size symlink", in the order HashWorkspace returns
// (sorted by path). An empty workspace hashes as the empty string's absence:
// the digest of no lines, so a missing workspace and an empty one differ only
// when the caller records that the workspace was gone.
func FilesSHA256(files []File) string {
	h := sha256.New()
	for _, f := range files {
		kind := f.SHA256
		if f.Symlink {
			kind = "symlink"
		}
		fmt.Fprintf(h, "%s %d %s\n", f.Path, f.Size, kind)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// HashWorkspaceDigest hashes the workspace at root the same way a pack lists it.
// A missing directory returns an error so the caller can leave the hash empty
// rather than record the digest of an empty listing. So does a workspace with
// more files than a pack lists: its digest would leave files out unnoticed.
func HashWorkspaceDigest(root string) (string, error) {
	files, truncated, err := HashWorkspace(root)
	if err != nil {
		return "", err
	}
	if truncated {
		return "", fmt.Errorf("workspace has more than %d files", MaxFiles)
	}
	return FilesSHA256(files), nil
}
