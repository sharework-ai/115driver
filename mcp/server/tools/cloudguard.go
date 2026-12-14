package tools

import (
	"fmt"
	"strconv"
	"strings"
	"sync"

	"github.com/SheltonZhu/115driver/pkg/driver"
)

// panAPIClient is the subset of *driver.Pan115Client used by CloudGuard.
// It exists so guard logic can be exercised with a stub client in tests.
type panAPIClient interface {
	Stat(fileID string) (*driver.FileStatInfo, error)
	List(dirID string, opts ...driver.ListOption) (*[]driver.File, error)
	Search(opts *driver.SearchOption) (*driver.SearchResult, error)
	ListRecycleBin(offset, limit int) ([]driver.RecycleBinItem, error)
}

// CloudGuard restricts MCP cloud tools to a single directory subtree in 115.
//
// Membership is verified with Stat: the ancestors of a file must contain the
// guarded root ID. Verified IDs are cached, and IDs plus pick codes surfaced
// by root-scoped tool results are remembered so download tools can verify a
// pick code actually belongs to the guarded subtree.
type CloudGuard struct {
	client   panAPIClient
	rootID   string
	rootPath string

	mu        sync.Mutex
	allowed   map[string]bool
	pickCodes map[string]bool
}

const (
	recyclePageSize        = 100
	maxRecycleLookupPages  = 10
)

// NewCloudGuard resolves the cloud root spec (directory ID or absolute path)
// against 115 and returns a guard rooted at that directory. The spec must not
// be empty; callers decide whether an empty spec means "no restriction".
func NewCloudGuard(client panAPIClient, spec string) (*CloudGuard, error) {
	if client == nil {
		return nil, fmt.Errorf("cloud guard requires a 115 client")
	}
	spec = strings.TrimSpace(spec)
	if spec == "" {
		return nil, fmt.Errorf("cloud root spec is empty")
	}

	g := &CloudGuard{
		client:    client,
		allowed:   map[string]bool{},
		pickCodes: map[string]bool{},
	}

	if strings.HasPrefix(spec, "/") {
		if err := g.resolveRootByPath(spec); err != nil {
			return nil, err
		}
		return g, nil
	}

	if isNumericID(spec) {
		if err := g.resolveRootByID(spec); err != nil {
			return nil, err
		}
		return g, nil
	}

	// A bare name is treated as a first-level directory path.
	if err := g.resolveRootByPath("/" + spec); err != nil {
		return nil, err
	}
	return g, nil
}

func isNumericID(spec string) bool {
	_, err := strconv.ParseInt(spec, 10, 64)
	return err == nil
}

func (g *CloudGuard) resolveRootByID(id string) error {
	if id == "0" {
		return fmt.Errorf("cloud root cannot be the drive root (0); choose a specific directory")
	}
	info, err := g.client.Stat(id)
	if err != nil {
		return fmt.Errorf("cloud root directory %s not found: %w", id, err)
	}
	if !info.IsDirectory {
		return fmt.Errorf("cloud root %s is a file, not a directory", id)
	}
	g.rootID = id
	g.rootPath = buildDisplayPath(info)
	g.rememberIDs(id)
	return nil
}

func (g *CloudGuard) resolveRootByPath(spec string) error {
	parts := splitCloudPath(spec)
	if len(parts) == 0 {
		return fmt.Errorf("cloud root path %q does not name a directory", spec)
	}

	cur := "0"
	for _, part := range parts {
		files, err := g.client.List(cur)
		if err != nil {
			return fmt.Errorf("failed to resolve cloud root path %q (listing %s): %w", spec, cur, err)
		}
		found := ""
		for _, f := range *files {
			if f.IsDirectory && f.Name == part {
				found = f.FileID
				break
			}
		}
		if found == "" {
			return fmt.Errorf("directory %q not found while resolving cloud root path %q", part, spec)
		}
		cur = found
	}

	g.rootID = cur
	g.rootPath = "/" + strings.Join(parts, "/")
	g.rememberIDs(cur)
	return nil
}

func splitCloudPath(spec string) []string {
	var parts []string
	for _, part := range strings.Split(strings.TrimPrefix(spec, "/"), "/") {
		if part = strings.TrimSpace(part); part != "" {
			parts = append(parts, part)
		}
	}
	return parts
}

// buildDisplayPath renders /ancestor/.../name from a stat result. Cosmetic only.
func buildDisplayPath(info *driver.FileStatInfo) string {
	var sb strings.Builder
	for _, p := range info.Parents {
		if p == nil || p.Name == "" {
			continue
		}
		sb.WriteString("/")
		sb.WriteString(p.Name)
	}
	sb.WriteString("/")
	sb.WriteString(info.Name)
	return sb.String()
}

// RootID returns the guarded root directory ID.
func (g *CloudGuard) RootID() string { return g.rootID }

// RootPath returns the guarded root directory path as resolved at startup.
func (g *CloudGuard) RootPath() string { return g.rootPath }

// CheckID allows id when it is the guarded root itself or sits under it.
func (g *CloudGuard) CheckID(id string) error {
	id = strings.TrimSpace(id)
	if id == "" {
		return fmt.Errorf("empty 115 file ID")
	}

	g.mu.Lock()
	known := g.allowed[id]
	g.mu.Unlock()
	if known || id == g.rootID {
		g.rememberIDs(id)
		return nil
	}

	info, err := g.client.Stat(id)
	if err != nil {
		return fmt.Errorf("cannot verify 115 ID %s: %w", id, err)
	}
	for _, p := range info.Parents {
		if p != nil && p.ID == g.rootID {
			g.rememberIDs(id)
			return nil
		}
	}
	return fmt.Errorf("115 ID %s (%s) is outside the allowed cloud root %s (%s)",
		id, info.Name, g.rootID, g.rootPath)
}

// CheckIDs applies CheckID to every id.
func (g *CloudGuard) CheckIDs(ids ...string) error {
	for _, id := range ids {
		if err := g.CheckID(id); err != nil {
			return err
		}
	}
	return nil
}

// CheckMutableID rejects operations that would alter the guarded root itself
// (delete, rename, move, copy of the root directory).
func (g *CloudGuard) CheckMutableID(id string) error {
	if strings.TrimSpace(id) == g.rootID {
		return fmt.Errorf("the cloud root %s (%s) cannot be modified or deleted by MCP tools", g.rootID, g.rootPath)
	}
	return g.CheckID(id)
}

// CheckMutableIDs applies CheckMutableID to every id.
func (g *CloudGuard) CheckMutableIDs(ids ...string) error {
	for _, id := range ids {
		if err := g.CheckMutableID(id); err != nil {
			return err
		}
	}
	return nil
}

// CheckPickCode only accepts pick codes that were surfaced by root-scoped tool
// results earlier in this session. An unknown pick code cannot be proven to
// belong to the guarded subtree and is rejected.
func (g *CloudGuard) CheckPickCode(pickCode string) error {
	pickCode = strings.TrimSpace(pickCode)
	if pickCode == "" {
		return fmt.Errorf("empty pick code")
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.pickCodes[pickCode] {
		return nil
	}
	return fmt.Errorf("pick code %q is not known to belong to the allowed cloud root %s; obtain it from a root-scoped tool result in this session",
		pickCode, g.rootPath)
}

// RememberIDs marks IDs as verified members of the guarded subtree.
func (g *CloudGuard) RememberIDs(ids ...string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, id := range ids {
		if id = strings.TrimSpace(id); id != "" {
			g.allowed[id] = true
		}
	}
}

func (g *CloudGuard) rememberIDs(ids ...string) { g.RememberIDs(ids...) }

// RememberPickCodes marks pick codes as belonging to the guarded subtree.
func (g *CloudGuard) RememberPickCodes(pickCodes ...string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, pc := range pickCodes {
		if pc = strings.TrimSpace(pc); pc != "" {
			g.pickCodes[pc] = true
		}
	}
}

// CheckRecycleItems verifies that recycle bin entries were originally located
// inside the guarded root, by matching entry IDs against the recycle bin list.
func (g *CloudGuard) CheckRecycleItems(itemIDs ...string) error {
	if len(itemIDs) == 0 {
		return nil
	}

	origin := map[string]string{}
	for page := 0; page < maxRecycleLookupPages; page++ {
		items, err := g.client.ListRecycleBin(page*recyclePageSize, recyclePageSize)
		if err != nil {
			return fmt.Errorf("cannot verify recycle bin items: %w", err)
		}
		for _, item := range items {
			origin[item.FileId] = string(item.ParentId)
		}
		if len(items) < recyclePageSize {
			break
		}
	}

	for _, id := range itemIDs {
		parentID, ok := origin[id]
		if !ok {
			return fmt.Errorf("recycle bin item %s was not found in the recycle bin list; cannot verify it belongs to cloud root %s", id, g.rootPath)
		}
		if err := g.CheckID(parentID); err != nil {
			return fmt.Errorf("recycle bin item %s was originally outside the allowed cloud root %s", id, g.rootPath)
		}
	}
	return nil
}
