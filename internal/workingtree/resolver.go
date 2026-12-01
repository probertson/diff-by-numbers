// Package workingtree reads Excerpt content. It is the file-reading half of the
// git adapter: the review core names a Round, and this reads what that Round
// holds, so nothing the Reviewer sees was supplied by the agent.
package workingtree

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/probertson/diff-by-numbers/internal/git"
	"github.com/probertson/diff-by-numbers/internal/review"
)

// blobRef names one file as one git object holds it: a Round Snapshot for the
// after-side, a merge-base for the before-side.
type blobRef struct{ repository, rev, file string }

// Resolver reads Excerpt content: the after-side from the Round Snapshot, and the
// before-side from the merge-base the Change Set was derived from.
//
// Both are immutable git objects, so what is read from them is cached for good —
// the view is re-resolved on every poll, and re-shelling out to git each time
// would be needless. A new round names new objects, so nothing ever needs
// clearing for one.
type Resolver struct {
	files  map[blobRef][]string  // the lines of each file read, by the object read from
	blobs  map[blobRef]string    // each posted file's blob id, by its snapshot
	hashed map[string]hashOnDisk // each file's blob id on disk, by its path, as last hashed
}

// hashOnDisk is the blob id git would store for a file, and the file's size and
// time of change when it was hashed: hashing shells out to git, so a file is
// hashed again only once one of them moves.
type hashOnDisk struct {
	id      string
	size    int64
	changed time.Time
}

func NewResolver() *Resolver {
	return &Resolver{files: map[blobRef][]string{}, blobs: map[blobRef]string{}, hashed: map[string]hashOnDisk{}}
}

// Resolve reads the named range as the Round holds it. It refuses rather than
// approximates: a range the source cannot satisfy is a problem to show the
// Reviewer, never a partial answer.
func (r *Resolver) Resolve(e review.Excerpt, round review.RoundSource) ([]review.Line, error) {
	all, err := r.ReadFile(e.Repository, e.File, e.Side, round)
	if err != nil {
		return nil, err
	}
	what := e.File
	if e.Side == review.OldSide {
		what = "the before-side of " + e.File
	}
	return linesInRange(all, e, what)
}

// ReadFile reads one side of a whole file as the Round holds it: the after-side
// from its snapshot, or from the working tree for a repository git could not
// snapshot, and the before-side at its merge-base.
func (r *Resolver) ReadFile(repository, file string, side review.Side, round review.RoundSource) ([]string, error) {
	if side == review.OldSide {
		base, ok := round.Bases[repository]
		if !ok {
			return nil, fmt.Errorf("the before-side of %s cannot be read: no merge-base is known for %s", file, repository)
		}
		return r.read(blobRef{repository, base, file}, git.ReadFileAt)
	}
	snapshot, ok := round.Snapshots[repository]
	if !ok {
		return readOnDisk(repository, file)
	}
	return r.read(blobRef{repository, snapshot, file}, git.ReadBlob)
}

// readOnDisk reads the after-side from the working tree, for a repository git
// could not snapshot. Nothing is cached, since the file can change.
func readOnDisk(repository, file string) ([]string, error) {
	content, err := os.ReadFile(filepath.Join(repository, filepath.FromSlash(file)))
	if err != nil {
		return nil, fmt.Errorf("could not read %s: %w", file, err)
	}
	return splitLines(string(content)), nil
}

// read returns a file's lines as a git object holds them, reading each one once.
func (r *Resolver) read(ref blobRef, from func(root, rev, file string) ([]string, error)) ([]string, error) {
	if lines, ok := r.files[ref]; ok {
		return lines, nil
	}
	lines, err := from(ref.repository, ref.rev, ref.file)
	if err != nil {
		return nil, err
	}
	r.files[ref] = lines
	return lines, nil
}

// ChangedOnDisk reports whether a file has been edited since the snapshot was
// taken, by comparing the blob the snapshot holds with what git would store for
// the file now. The snapshot's side never changes, so only the file on disk is
// hashed each time. A file that can no longer be read, or that the snapshot does
// not hold, has changed.
func (r *Resolver) ChangedOnDisk(repository, snapshot, file string) bool {
	ref := blobRef{repository, snapshot, file}
	posted, ok := r.blobs[ref]
	if !ok {
		id, err := git.BlobID(repository, snapshot, file)
		if err != nil {
			return true
		}
		posted = id
		r.blobs[ref] = id
	}
	current, err := r.hashOnDisk(repository, file)
	return err != nil || current != posted
}

// hashOnDisk is the blob id git would store for a file now. The view is built
// on every poll and every action, so a file is hashed again only when its size
// or time of change has moved since it was last hashed.
func (r *Resolver) hashOnDisk(repository, file string) (string, error) {
	path := filepath.Join(repository, file)
	info, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	if last, ok := r.hashed[path]; ok && last.size == info.Size() && last.changed.Equal(info.ModTime()) {
		return last.id, nil
	}
	id, err := git.HashFile(repository, file)
	if err != nil {
		return "", err
	}
	r.hashed[path] = hashOnDisk{id: id, size: info.Size(), changed: info.ModTime()}
	return id, nil
}

// linesInRange takes an Excerpt's range out of a file's lines, refusing one the
// file is too short to satisfy. what names the file in the refusal.
func linesInRange(all []string, e review.Excerpt, what string) ([]review.Line, error) {
	if e.LastLine > len(all) {
		return nil, fmt.Errorf("%s has %d lines, but the Excerpt asks for %d-%d", what, len(all), e.FirstLine, e.LastLine)
	}
	lines := make([]review.Line, 0, e.LastLine-e.FirstLine+1)
	for n := e.FirstLine; n <= e.LastLine; n++ {
		lines = append(lines, review.Line{Number: n, Text: all[n-1]})
	}
	return lines, nil
}

// splitLines splits file content into lines without inventing a final empty
// line for a trailing newline, and without losing a final unterminated one.
func splitLines(content string) []string {
	if content == "" {
		return nil
	}
	lines := strings.Split(content, "\n")
	if lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}

// The resolver is both things the review core reads code through. Asserted here
// so a signature drift is a build failure, not warnings that silently stop.
var (
	_ review.Resolver   = (*Resolver)(nil)
	_ review.DiskWatch  = (*Resolver)(nil)
	_ review.FileReader = (*Resolver)(nil)
)
