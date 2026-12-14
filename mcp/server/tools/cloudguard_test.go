package tools

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/SheltonZhu/115driver/pkg/driver"
)

// stubPan implements panAPIClient with canned responses.
type stubPan struct {
	stats   map[string]*driver.FileStatInfo
	lists   map[string][]driver.File
	recycle []driver.RecycleBinItem

	statCalls map[string]int
	listCalls map[string]int
}

func newStubPan() *stubPan {
	return &stubPan{
		stats:     map[string]*driver.FileStatInfo{},
		lists:     map[string][]driver.File{},
		statCalls: map[string]int{},
		listCalls: map[string]int{},
	}
}

func (s *stubPan) addDir(id, name, parentID string) {
	parents := []*driver.DirInfo{}
	if parentID != "" {
		if p, ok := s.stats[parentID]; ok {
			parents = append(parents, p.Parents...)
			parents = append(parents, &driver.DirInfo{ID: parentID, Name: p.Name})
		}
	}
	s.stats[id] = &driver.FileStatInfo{
		Name:        name,
		IsDirectory: true,
		Parents:     parents,
	}
}

func (s *stubPan) Stat(fileID string) (*driver.FileStatInfo, error) {
	s.statCalls[fileID]++
	if info, ok := s.stats[fileID]; ok {
		return info, nil
	}
	return nil, fmt.Errorf("file not found: %s", fileID)
}

func (s *stubPan) List(dirID string, _ ...driver.ListOption) (*[]driver.File, error) {
	s.listCalls[dirID]++
	files, ok := s.lists[dirID]
	if !ok {
		return nil, fmt.Errorf("cannot list %s", dirID)
	}
	cp := make([]driver.File, len(files))
	copy(cp, files)
	return &cp, nil
}

func (s *stubPan) Search(*driver.SearchOption) (*driver.SearchResult, error) {
	return &driver.SearchResult{}, nil
}

func (s *stubPan) ListRecycleBin(offset, limit int) ([]driver.RecycleBinItem, error) {
	if offset >= len(s.recycle) {
		return []driver.RecycleBinItem{}, nil
	}
	end := offset + limit
	if end > len(s.recycle) {
		end = len(s.recycle)
	}
	return s.recycle[offset:end], nil
}

// buildTree creates root(111)/sub(222) with a sibling outside(999) at drive root.
func buildTree(t *testing.T) (*stubPan, *CloudGuard) {
	t.Helper()
	st := newStubPan()
	st.addDir("111", "backup", "")
	st.addDir("222", "sub", "111")
	st.stats["999"] = &driver.FileStatInfo{Name: "elsewhere", IsDirectory: true, Parents: nil}
	st.lists["0"] = []driver.File{
		{FileID: "111", Name: "backup", IsDirectory: true, PickCode: "pc-root"},
		{FileID: "999", Name: "elsewhere", IsDirectory: true, PickCode: "pc-outside"},
	}
	st.lists["111"] = []driver.File{
		{FileID: "222", Name: "sub", IsDirectory: true, PickCode: "pc-sub"},
		{FileID: "333", Name: "a.bin", IsDirectory: false, PickCode: "pc-333"},
	}

	g, err := NewCloudGuard(st, "111")
	if err != nil {
		t.Fatalf("NewCloudGuard failed: %v", err)
	}
	return st, g
}

func TestNewCloudGuardByID(t *testing.T) {
	st, g := buildTree(t)
	if g.RootID() != "111" {
		t.Fatalf("expected root 111, got %s", g.RootID())
	}
	if g.RootPath() != "/backup" {
		t.Fatalf("expected display path /backup, got %s", g.RootPath())
	}
	// Root resolution must not rely on later Stat calls for the root itself.
	if st.statCalls["111"] != 1 {
		t.Fatalf("expected exactly one Stat for root resolution, got %d", st.statCalls["111"])
	}
}

func TestNewCloudGuardByPath(t *testing.T) {
	st := newStubPan()
	st.addDir("111", "backup", "")
	st.addDir("222", "sub", "111")
	st.lists["0"] = []driver.File{{FileID: "111", Name: "backup", IsDirectory: true}}
	st.lists["111"] = []driver.File{{FileID: "222", Name: "sub", IsDirectory: true}}

	g, err := NewCloudGuard(st, "/backup/sub")
	if err != nil {
		t.Fatalf("NewCloudGuard failed: %v", err)
	}
	if g.RootID() != "222" || g.RootPath() != "/backup/sub" {
		t.Fatalf("unexpected root: %s (%s)", g.RootID(), g.RootPath())
	}

	if _, err := NewCloudGuard(st, "/backup/missing"); err == nil {
		t.Fatal("expected missing path component to be rejected")
	}
	if _, err := NewCloudGuard(st, "/"); err == nil {
		t.Fatal("expected bare / to be rejected")
	}
}

func TestNewCloudGuardRejectsBadSpecs(t *testing.T) {
	st := newStubPan()

	if _, err := NewCloudGuard(st, ""); err == nil {
		t.Fatal("expected empty spec to be rejected")
	}
	if _, err := NewCloudGuard(st, "0"); err == nil {
		t.Fatal("expected drive root 0 to be rejected")
	}
	if _, err := NewCloudGuard(st, "404"); err == nil {
		t.Fatal("expected unknown ID to be rejected")
	}

	st.addDir("555", "file-or-dir", "")
	st.stats["555"].IsDirectory = false
	if _, err := NewCloudGuard(st, "555"); err == nil {
		t.Fatal("expected file root to be rejected")
	}

	if _, err := NewCloudGuard(st, "/file-or-dir"); err == nil {
		t.Fatal("expected unresolvable path to be rejected")
	}
}

func TestCheckIDAllowsRootSubtreeAndRejectsOutside(t *testing.T) {
	st, g := buildTree(t)

	if err := g.CheckID("111"); err != nil {
		t.Fatalf("root must be allowed: %v", err)
	}
	if err := g.CheckID("222"); err != nil {
		t.Fatalf("child under root must be allowed: %v", err)
	}
	if err := g.CheckID("999"); err == nil {
		t.Fatal("directory outside root must be rejected")
	}

	// IDs not present at all cannot be verified and must fail closed.
	if err := g.CheckID("404"); err == nil {
		t.Fatal("unverifiable ID must be rejected")
	}

	// The positive verdict must be cached: no further Stat for 222.
	before := st.statCalls["222"]
	if err := g.CheckID("222"); err != nil {
		t.Fatalf("cached membership check failed: %v", err)
	}
	if st.statCalls["222"] != before {
		t.Fatal("expected cached membership to avoid a Stat call")
	}
}

func TestCheckMutableIDProtectsRoot(t *testing.T) {
	_, g := buildTree(t)

	if err := g.CheckMutableID("111"); err == nil {
		t.Fatal("mutations of the guarded root must be rejected")
	}
	if err := g.CheckMutableID("222"); err != nil {
		t.Fatalf("mutations inside the root must be allowed: %v", err)
	}
	if err := g.CheckMutableIDs("222", "333"); err == nil {
		t.Fatal("a batch containing an unknown ID must be rejected")
	}
}

func TestPickCodeSessionScope(t *testing.T) {
	_, g := buildTree(t)

	if err := g.CheckPickCode("pc-333"); err == nil {
		t.Fatal("unknown pick code must be rejected before it is remembered")
	}

	g.RememberPickCodes("pc-333")
	if err := g.CheckPickCode("pc-333"); err != nil {
		t.Fatalf("remembered pick code must be accepted: %v", err)
	}
	if err := g.CheckPickCode("pc-outside"); err == nil {
		t.Fatal("pick code from outside the root must stay rejected")
	}
	if err := g.CheckPickCode(""); err == nil {
		t.Fatal("empty pick code must be rejected")
	}
}

func TestRememberIDsSkipStat(t *testing.T) {
	st, g := buildTree(t)

	g.RememberIDs("444")
	if err := g.CheckID("444"); err != nil {
		t.Fatalf("remembered ID must be allowed: %v", err)
	}
	if st.statCalls["444"] != 0 {
		t.Fatal("remembered IDs must not require a Stat call")
	}
}

func TestCheckRecycleItems(t *testing.T) {
	st, g := buildTree(t)
	st.recycle = []driver.RecycleBinItem{
		{FileId: "r1", FileName: "a.bin", ParentId: "111"},  // from inside root
		{FileId: "r2", FileName: "b.bin", ParentId: "999"},  // from outside root
		{FileId: "r3", FileName: "c.bin", ParentId: ""},     // drive-root orphan
	}

	if err := g.CheckRecycleItems("r1"); err != nil {
		t.Fatalf("item originally inside root must be allowed: %v", err)
	}
	if err := g.CheckRecycleItems("r2"); err == nil {
		t.Fatal("item originally outside root must be rejected")
	}
	if err := g.CheckRecycleItems("r3"); err == nil {
		t.Fatal("item with unverifiable origin must be rejected")
	}
	if err := g.CheckRecycleItems("missing"); err == nil {
		t.Fatal("unknown recycle item must be rejected")
	}
	if err := g.CheckRecycleItems(); err != nil {
		t.Fatalf("empty request must pass: %v", err)
	}
}

func TestCheckRecycleItemsPaginates(t *testing.T) {
	st, g := buildTree(t)
	for i := 0; i < 150; i++ {
		st.recycle = append(st.recycle, driver.RecycleBinItem{
			FileId:   fmt.Sprintf("x%d", i),
			ParentId: "111",
		})
	}

	if err := g.CheckRecycleItems("x140"); err != nil {
		t.Fatalf("item on the second page must be found: %v", err)
	}
}

// denyHandlerCase exercises a tool handler with a guard that must deny the
// request before any client call happens (client is nil on purpose).
func TestHandlersDenyBeforeClientUse(t *testing.T) {
	_, g := buildTree(t)

	ft := NewFileTools(nil, WithCloudGuard(g))
	res, _, _ := ft.mkdir(context.Background(), nil, MkdirArgs{ParentID: "999", Name: "x"})
	if !res.IsError {
		t.Fatal("mkdir outside root must be denied")
	}
	res, _, _ = ft.delete(context.Background(), nil, DeleteArgs{FileIDs: []string{"111"}})
	if !res.IsError {
		t.Fatal("deleting the guarded root must be denied")
	}
	res, _, _ = ft.delete(context.Background(), nil, DeleteArgs{FileIDs: []string{"999"}})
	if !res.IsError {
		t.Fatal("delete outside root must be denied")
	}
	res, _, _ = ft.rename(context.Background(), nil, RenameArgs{FileID: "999", NewName: "x"})
	if !res.IsError {
		t.Fatal("rename outside root must be denied")
	}
	res, _, _ = ft.move(context.Background(), nil, MoveArgs{DirID: "999", FileIDs: []string{"222"}})
	if !res.IsError {
		t.Fatal("move into a directory outside root must be denied")
	}
	res, _, _ = ft.copy(context.Background(), nil, CopyArgs{DirID: "111", FileIDs: []string{"999"}})
	if !res.IsError {
		t.Fatal("copying a file outside root must be denied")
	}
	res, _, _ = ft.stat(context.Background(), nil, StatArgs{FileID: "999"})
	if !res.IsError {
		t.Fatal("stat outside root must be denied")
	}
	res, _, _ = ft.uploadFromURL(context.Background(), nil, UploadFromURLArgs{URL: "https://example.com/a.bin", DirID: "999"})
	if !res.IsError {
		t.Fatal("upload_from_url outside root must be denied")
	}
	res, _, _ = ft.uploadFromLocal(context.Background(), nil, UploadFromLocalArgs{LocalPath: "/tmp/a.bin", DirID: "999"})
	if !res.IsError {
		t.Fatal("upload_from_local outside root must be denied")
	}
	res, _, _ = ft.downloadFile(context.Background(), nil, DownloadFileArgs{PickCode: "pc-outside", LocalPath: "/tmp/a"})
	if !res.IsError {
		t.Fatal("download of an unscoped pick code must be denied")
	}
	res, _, _ = ft.getDownloadInfo(context.Background(), nil, GetDownloadInfoArgs{PickCode: "pc-outside"})
	if !res.IsError {
		t.Fatal("get_download_info of an unscoped pick code must be denied")
	}

	dt := NewDirTools(nil, WithDirCloudGuard(g))
	res, _, _ = dt.listDirectory(context.Background(), nil, ListDirectoryArgs{DirID: "999"})
	if !res.IsError {
		t.Fatal("listDirectory outside root must be denied")
	}

	ot := NewOfflineTools(nil,
		WithOfflineCloudGuard(g),
		WithOfflineDestructiveTools(true),
	)
	res, _, _ = ot.deleteOfflineTasks(context.Background(), nil, DeleteOfflineTasksArgs{Hashes: []string{"h1"}, DeleteFiles: true})
	if !res.IsError {
		t.Fatal("delete_files must be denied under cloud root restriction")
	}

	rt := NewRecycleTools(nil,
		WithRecycleCloudGuard(g),
		WithRecycleDestructiveTools(true),
	)
	res, _, _ = rt.revertRecycleBin(context.Background(), nil, RevertRecycleArgs{ItemIDs: []string{"r2"}})
	if !res.IsError {
		t.Fatal("reverting an outside-origin recycle item must be denied")
	}
	res, _, _ = rt.cleanRecycleBin(context.Background(), nil, CleanRecycleArgs{ItemIDs: []string{"r2"}})
	if !res.IsError {
		t.Fatal("cleaning an outside-origin recycle item must be denied")
	}
}

func TestErrorsMentionIDAndRoot(t *testing.T) {
	_, g := buildTree(t)
	err := g.CheckID("999")
	if err == nil {
		t.Fatal("expected error for outside ID")
	}
	if !strings.Contains(err.Error(), "999") || !strings.Contains(err.Error(), "/backup") {
		t.Fatalf("error should mention the ID and the root path, got: %v", err)
	}
}
