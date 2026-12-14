package server

import (
	"context"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/SheltonZhu/115driver/mcp/server/tools"
	"github.com/SheltonZhu/115driver/pkg/driver"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Server represents the 115driver MCP server
type Server struct {
	mcpServer         *mcp.Server
	client            *driver.Pan115Client
	defaultSaveDir    string
	localRoot         string
	cloudRootSpec     string
	downloadTimeout   time.Duration
	urlUploadMaxBytes int64
	downloadMaxBytes  int64
	allowDestructive  bool
}

// NewServer creates a new 115driver MCP server
func NewServer() *Server {
	return &Server{
		downloadTimeout:   2 * time.Hour,
		urlUploadMaxBytes: 2 << 30,
		downloadMaxBytes:  0,
		mcpServer: mcp.NewServer(&mcp.Implementation{
			Name:    "115driver-mcp-server",
			Version: "1.0.0",
		}, nil),
	}
}

// WithClient sets the 115 driver client for the server
func (s *Server) WithClient(client *driver.Pan115Client) *Server {
	s.client = client
	return s
}

// WithDefaultSaveDir sets the default offline download directory name
func (s *Server) WithDefaultSaveDir(dir string) *Server {
	s.defaultSaveDir = dir
	return s
}

// WithLocalRoot restricts local file tools to paths under root. Empty disables them.
func (s *Server) WithLocalRoot(root string) *Server {
	s.localRoot = root
	return s
}

// WithCloudRoot restricts MCP cloud tools to the 115 directory identified by
// spec (a directory ID or an absolute path). Empty disables the restriction.
func (s *Server) WithCloudRoot(spec string) *Server {
	s.cloudRootSpec = spec
	return s
}

// WithDownloadTimeout sets the total timeout for MCP HTTP transfers. Zero disables it.
func (s *Server) WithDownloadTimeout(timeout time.Duration) *Server {
	s.downloadTimeout = timeout
	return s
}

// WithTransferSizeLimits sets size limits for MCP HTTP transfers. Zero disables a limit.
func (s *Server) WithTransferSizeLimits(urlUploadMaxBytes, downloadMaxBytes int64) *Server {
	s.urlUploadMaxBytes = urlUploadMaxBytes
	s.downloadMaxBytes = downloadMaxBytes
	return s
}

// WithDestructiveTools controls MCP tools that mutate 115 cloud state.
func (s *Server) WithDestructiveTools(allow bool) *Server {
	s.allowDestructive = allow
	return s
}

// Start runs the MCP server
func (s *Server) Start(ctx context.Context) error {
	// Resolve the cloud root restriction before any tool can serve requests.
	var guard *tools.CloudGuard
	if strings.TrimSpace(s.cloudRootSpec) != "" {
		g, err := tools.NewCloudGuard(s.client, s.cloudRootSpec)
		if err != nil {
			return fmt.Errorf("invalid --cloud-root: %w", err)
		}
		guard = g
		log.Printf("Cloud root restriction active: %s (%s)", guard.RootID(), guard.RootPath())
	}

	// Register all tools
	s.registerTools(guard)

	// Run the server on the stdio transport
	if err := s.mcpServer.Run(ctx, &mcp.StdioTransport{}); err != nil {
		log.Printf("Server failed: %v", err)
		return err
	}
	return nil
}

// registerTools registers all available tools with the MCP server
func (s *Server) registerTools(guard *tools.CloudGuard) {
	// Register account tools
	accountTools := tools.NewAccountTools(s.client)
	accountTools.RegisterTools(s.mcpServer)

	// Register directory tools
	dirTools := tools.NewDirTools(s.client, tools.WithDirCloudGuard(guard))
	dirTools.RegisterTools(s.mcpServer)

	// Register file tools
	fileTools := tools.NewFileTools(
		s.client,
		tools.WithLocalRoot(s.localRoot),
		tools.WithCloudGuard(guard),
		tools.WithDownloadTimeout(s.downloadTimeout),
		tools.WithURLUploadMaxBytes(s.urlUploadMaxBytes),
		tools.WithDownloadMaxBytes(s.downloadMaxBytes),
		tools.WithDestructiveTools(s.allowDestructive),
	)
	fileTools.RegisterTools(s.mcpServer)

	// Register recycle tools
	recycleTools := tools.NewRecycleTools(s.client,
		tools.WithRecycleDestructiveTools(s.allowDestructive),
		tools.WithRecycleCloudGuard(guard),
	)
	recycleTools.RegisterTools(s.mcpServer)

	// Register share tools
	shareTools := tools.NewShareTools(s.client)
	shareTools.RegisterTools(s.mcpServer)

	// Register search tools
	searchTools := tools.NewSearchTools(s.client, tools.WithSearchCloudGuard(guard))
	searchTools.RegisterTools(s.mcpServer)

	// Register offline tools
	offlineTools := tools.NewOfflineTools(s.client,
		tools.WithOfflineDefaultSaveDir(s.defaultSaveDir),
		tools.WithOfflineDestructiveTools(s.allowDestructive),
		tools.WithOfflineCloudGuard(guard),
	)
	offlineTools.RegisterTools(s.mcpServer)
}
