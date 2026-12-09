// Command check-inference-boundary rejects new direct paid SDK/HTTP entry points
// outside the inference gateway. The legacy Gemini client is an explicit migration exception.
package main

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

func violations(root string) ([]string, error) {
	var failures []string
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			switch entry.Name() {
			case ".git", "node_modules", "build", "graphify-out", "vendor":
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		relative, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		relative = filepath.ToSlash(relative)
		if strings.HasPrefix(relative, "internal/inference/") || strings.HasPrefix(relative, "cmd/check-inference-boundary/") {
			return nil
		}
		files := token.NewFileSet()
		tree, err := parser.ParseFile(files, path, nil, 0)
		if err != nil {
			return err
		}
		fail := func(position token.Pos, reason string) {
			failures = append(failures, fmt.Sprintf("%s:%d: %s", relative, files.Position(position).Line, reason))
		}
		ast.Inspect(tree, func(node ast.Node) bool {
			if call, ok := node.(*ast.CallExpr); ok {
				if selector, ok := call.Fun.(*ast.SelectorExpr); ok {
					switch selector.Sel.Name {
					case "Converse", "ConverseStream", "InvokeModel", "InvokeModelWithResponseStream", "GenerateContent", "GenerateContentStream":
						fail(call.Pos(), "direct paid inference call must live in internal/inference")
					}
				}
			}
			if literal, ok := node.(*ast.BasicLit); ok && literal.Kind == token.STRING {
				value, err := strconv.Unquote(literal.Value)
				if err != nil {
					return true
				}
				if strings.Contains(value, "/service/bedrockruntime") {
					fail(literal.Pos(), "Bedrock runtime SDK must remain behind the gateway")
				}
				if relative != "internal/provider/gemini/client.go" {
					for _, endpoint := range []string{"generativelanguage.googleapis.com", ":generateContent", ":streamGenerateContent", "api.anthropic.com", "api.openai.com"} {
						if strings.Contains(value, endpoint) {
							fail(literal.Pos(), "direct paid HTTP endpoint must live behind the gateway")
							break
						}
					}
				}
			}
			return true
		})
		return nil
	})
	return failures, err
}
func main() {
	failures, err := violations(".")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	for _, failure := range failures {
		fmt.Fprintln(os.Stderr, failure)
	}
	if len(failures) > 0 {
		os.Exit(1)
	}
	fmt.Println("Inference boundary check passed (legacy Gemini client remains an explicit migration exception).")
}
