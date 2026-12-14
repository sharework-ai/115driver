package tools

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/SheltonZhu/115driver/pkg/driver"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// SearchTools holds search-related MCP tools
type SearchTools struct {
	client *driver.Pan115Client
	guard  *CloudGuard
}

type SearchToolsOption func(*SearchTools)

// WithSearchCloudGuard scopes search results to the guarded cloud subtree.
func WithSearchCloudGuard(guard *CloudGuard) SearchToolsOption {
	return func(st *SearchTools) {
		st.guard = guard
	}
}

// NewSearchTools creates a new SearchTools instance
func NewSearchTools(client *driver.Pan115Client, opts ...SearchToolsOption) *SearchTools {
	st := &SearchTools{
		client: client,
	}
	for _, opt := range opts {
		opt(st)
	}
	return st
}

// SearchArgs defines arguments for search tool
type SearchArgs struct {
	SearchValue string `json:"search_value" jsonschema:"search keyword"`
	Offset      int    `json:"offset,omitempty" jsonschema:"offset for pagination, default is 0"`
	Limit       int    `json:"limit,omitempty" jsonschema:"limit number of results, default is 30"`
	Type        int    `json:"type,omitempty" jsonschema:"file type filter, 0:all 1:folder 2:document 3:image 4:video 5:audio 6:archive"`
	Order       string `json:"order,omitempty" jsonschema:"sort field, e.g. file_name, user_ptime"`
	Asc         int    `json:"asc,omitempty" jsonschema:"ascending order, 0:descending 1:ascending"`
}

// RegisterTools registers search-related tools with the MCP server
func (st *SearchTools) RegisterTools(server *mcp.Server) {
	mcp.AddTool(server, &mcp.Tool{
		Name:        "search",
		Description: "Search for files and directories in the 115 cloud storage",
	}, st.search)
}

func (st *SearchTools) search(ctx context.Context, req *mcp.CallToolRequest, args SearchArgs) (*mcp.CallToolResult, any, error) {
	opts := &driver.SearchOption{
		SearchValue: args.SearchValue,
		Offset:      args.Offset,
		Limit:       args.Limit,
		Type:        args.Type,
		Order:       args.Order,
		Asc:         args.Asc,
	}

	if st.guard != nil {
		// Scope the query to the guarded subtree at the API level, and drop
		// any result the API still returns from outside it.
		opts.Cid = st.guard.RootID()
	}

	result, err := st.client.Search(opts)
	if err != nil {
		return &mcp.CallToolResult{
			Content: []mcp.Content{
				&mcp.TextContent{
					Text: fmt.Sprintf("Failed to search files: %v", err),
				},
			},
			IsError: true,
		}, nil, nil
	}

	filteredOut := 0
	if st.guard != nil {
		kept := make([]driver.File, 0, len(result.Files))
		for _, file := range result.Files {
			if err := st.guard.CheckID(file.FileID); err != nil {
				filteredOut++
				continue
			}
			kept = append(kept, file)
			st.guard.RememberPickCodes(file.PickCode)
		}
		result.Files = kept
	}

	// Convert files to a serializable format
	files := make([]map[string]interface{}, len(result.Files))
	for i, file := range result.Files {
		files[i] = map[string]interface{}{
			"file_id":      file.FileID,
			"parent_id":    file.ParentID,
			"name":         file.Name,
			"size":         file.Size,
			"pick_code":    file.PickCode,
			"sha1":         file.Sha1,
			"is_directory": file.IsDirectory,
			"star":         file.Star,
			"create_time":  file.CreateTime,
			"update_time":  file.UpdateTime,
		}
	}

	response := map[string]interface{}{
		"count": result.Count,
		"files": files,
		"offset": result.Offset,
		"page_size": result.PageSize,
		"order": result.Order,
		"is_asc": result.IsAsc,
	}
	if st.guard != nil {
		response["cloud_root"] = st.guard.RootPath()
		response["filtered_out"] = filteredOut
	}

	responseJSON, err := json.Marshal(response)
	if err != nil {
		return &mcp.CallToolResult{
			Content: []mcp.Content{
				&mcp.TextContent{
					Text: fmt.Sprintf("Failed to serialize search results: %v", err),
				},
			},
			IsError: true,
		}, nil, nil
	}

	return &mcp.CallToolResult{
		Content: []mcp.Content{
			&mcp.TextContent{
				Text: string(responseJSON),
			},
		},
	}, nil, nil
}