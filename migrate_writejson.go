// migrate_writejson.go - AST-based migration for writeJSON series functions
package main

import (
	"bytes"
	"flag"
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
)

// MigrationStats tracks migration statistics
type MigrationStats struct {
	FilesProcessed    int
	FilesModified     int
	CallsConverted    int
	ImportsAdded      int
	Errors            []string
}

func main() {
	dryRun := flag.Bool("dry-run", false, "Only report changes without modifying files")
	targetDir := flag.String("dir", "admin", "Target directory to migrate")
	flag.Parse()

	stats := &MigrationStats{}

	fmt.Println("=== writeJSON Migration Tool ===")
	fmt.Printf("Target: %s\n", *targetDir)
	fmt.Printf("Mode: %s\n\n", map[bool]string{true: "DRY-RUN", false: "EXECUTE"}[*dryRun])

	err := filepath.Walk(*targetDir, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}

		// Skip non-Go files and test files (optional)
		if info.IsDir() || !strings.HasSuffix(path, ".go") {
			return nil
		}

		stats.FilesProcessed++
		modified, err := migrateFile(path, *dryRun, stats)
		if err != nil {
			errMsg := fmt.Sprintf("%s: %v", path, err)
			stats.Errors = append(stats.Errors, errMsg)
			fmt.Printf("❌ %s\n", errMsg)
			return nil // Continue processing other files
		}

		if modified {
			stats.FilesModified++
		}
		return nil
	})

	if err != nil {
		fmt.Fprintf(os.Stderr, "Walk error: %v\n", err)
		os.Exit(1)
	}

	printStats(stats, *dryRun)

	if len(stats.Errors) > 0 {
		os.Exit(1)
	}
}

func migrateFile(path string, dryRun bool, stats *MigrationStats) (bool, error) {
	fset := token.NewFileSet()
	node, err := parser.ParseFile(fset, path, nil, parser.ParseComments)
	if err != nil {
		return false, fmt.Errorf("parse failed: %w", err)
	}

	visitor := &migrationVisitor{
		fset:     fset,
		modified: false,
		stats:    stats,
	}

	// First pass: check if migration needed
	ast.Walk(visitor, node)

	if !visitor.modified {
		return false, nil
	}

	// Add import if needed
	needsImport := visitor.needsImport
	importPath := "github.com/kaixuan/llm-gateway-go/internal/response"
	if needsImport && !hasImport(node, importPath) {
		addImport(node, importPath)
		stats.ImportsAdded++
	}

	if dryRun {
		fmt.Printf("✓ %s: would convert %d calls\n", path, visitor.callsInFile)
		return true, nil
	}

	// Write back
	var buf bytes.Buffer
	if err := format.Node(&buf, fset, node); err != nil {
		return false, fmt.Errorf("format failed: %w", err)
	}

	if err := os.WriteFile(path, buf.Bytes(), 0644); err != nil {
		return false, fmt.Errorf("write failed: %w", err)
	}

	fmt.Printf("✅ %s: converted %d calls\n", path, visitor.callsInFile)
	return true, nil
}

type migrationVisitor struct {
	fset        *token.FileSet
	modified    bool
	needsImport bool
	callsInFile int
	stats       *MigrationStats
}

func (v *migrationVisitor) Visit(node ast.Node) ast.Visitor {
	call, ok := node.(*ast.CallExpr)
	if !ok {
		return v
	}

	// Match function name
	var funcName string
	switch fun := call.Fun.(type) {
	case *ast.Ident:
		funcName = fun.Name
	default:
		return v
	}

	// Migration rules
	switch funcName {
	case "writeJSON":
		v.migrateWriteJSON(call)
	case "writeError":
		v.migrateWriteError(call)
	case "writeErrorWithCode":
		v.migrateWriteErrorWithCode(call)
	case "writeJSONOk":
		v.migrateWriteJSONOk(call)
	case "writeJSONErr":
		v.migrateWriteJSONErr(call)
	}

	return v
}

func (v *migrationVisitor) migrateWriteJSON(call *ast.CallExpr) {
	// writeJSON(w, status, v) → resp.WriteJSON(w, status, v)
	if len(call.Args) != 3 {
		return
	}

	call.Fun = &ast.SelectorExpr{
		X:   ast.NewIdent("respPkg"),
		Sel: ast.NewIdent("WriteJSON"),
	}

	v.modified = true
	v.needsImport = true
	v.callsInFile++
	v.stats.CallsConverted++
}

func (v *migrationVisitor) migrateWriteError(call *ast.CallExpr) {
	// writeError(w, status, msg) → resp.WriteJSONError(w, status, msg, nil)
	if len(call.Args) != 3 {
		return
	}

	call.Fun = &ast.SelectorExpr{
		X:   ast.NewIdent("respPkg"),
		Sel: ast.NewIdent("WriteJSONError"),
	}

	// Add nil as 4th parameter
	call.Args = append(call.Args, ast.NewIdent("nil"))

	v.modified = true
	v.needsImport = true
	v.callsInFile++
	v.stats.CallsConverted++
}

func (v *migrationVisitor) migrateWriteErrorWithCode(call *ast.CallExpr) {
	// writeErrorWithCode(w, status, code, msg) → resp.WriteJSONErrorWithCode(w, status, code, msg, nil)
	if len(call.Args) != 4 {
		return
	}

	call.Fun = &ast.SelectorExpr{
		X:   ast.NewIdent("respPkg"),
		Sel: ast.NewIdent("WriteJSONErrorWithCode"),
	}

	// Add nil as 5th parameter
	call.Args = append(call.Args, ast.NewIdent("nil"))

	v.modified = true
	v.needsImport = true
	v.callsInFile++
	v.stats.CallsConverted++
}

func (v *migrationVisitor) migrateWriteJSONOk(call *ast.CallExpr) {
	// writeJSONOk(w, v) → resp.WriteJSON(w, http.StatusOK, v)
	if len(call.Args) != 2 {
		return
	}

	call.Fun = &ast.SelectorExpr{
		X:   ast.NewIdent("respPkg"),
		Sel: ast.NewIdent("WriteJSON"),
	}

	// Insert http.StatusOK as 2nd parameter
	newArgs := []ast.Expr{
		call.Args[0], // w
		&ast.SelectorExpr{
			X:   ast.NewIdent("http"),
			Sel: ast.NewIdent("StatusOK"),
		},
		call.Args[1], // v
	}
	call.Args = newArgs

	v.modified = true
	v.needsImport = true
	v.callsInFile++
	v.stats.CallsConverted++
}

func (v *migrationVisitor) migrateWriteJSONErr(call *ast.CallExpr) {
	// writeJSONErr(w, status, msg) → resp.WriteJSONError(w, status, msg, nil)
	if len(call.Args) != 3 {
		return
	}

	call.Fun = &ast.SelectorExpr{
		X:   ast.NewIdent("respPkg"),
		Sel: ast.NewIdent("WriteJSONError"),
	}

	// Add nil as 4th parameter
	call.Args = append(call.Args, ast.NewIdent("nil"))

	v.modified = true
	v.needsImport = true
	v.callsInFile++
	v.stats.CallsConverted++
}

func hasImport(file *ast.File, path string) bool {
	for _, imp := range file.Imports {
		if imp.Path.Value == fmt.Sprintf(`"%s"`, path) {
			return true
		}
	}
	return false
}

func addImport(file *ast.File, path string) {
	newImport := &ast.ImportSpec{
		Name: ast.NewIdent("respPkg"), // Use alias to avoid conflicts
		Path: &ast.BasicLit{
			Kind:  token.STRING,
			Value: fmt.Sprintf(`"%s"`, path),
		},
	}

	// Find or create import declaration
	var importDecl *ast.GenDecl
	for _, decl := range file.Decls {
		if genDecl, ok := decl.(*ast.GenDecl); ok && genDecl.Tok == token.IMPORT {
			importDecl = genDecl
			break
		}
	}

	if importDecl == nil {
		// Create new import declaration
		importDecl = &ast.GenDecl{
			Tok: token.IMPORT,
			Specs: []ast.Spec{newImport},
		}
		// Insert after package declaration
		file.Decls = append([]ast.Decl{importDecl}, file.Decls...)
	} else {
		// Add to existing imports
		importDecl.Specs = append(importDecl.Specs, newImport)
	}
}

func printStats(stats *MigrationStats, dryRun bool) {
	fmt.Println("\n=== Migration Summary ===")
	fmt.Printf("Files processed: %d\n", stats.FilesProcessed)
	fmt.Printf("Files modified: %d\n", stats.FilesModified)
	fmt.Printf("Calls converted: %d\n", stats.CallsConverted)
	fmt.Printf("Imports added: %d\n", stats.ImportsAdded)

	if len(stats.Errors) > 0 {
		fmt.Printf("\n❌ Errors: %d\n", len(stats.Errors))
		for _, err := range stats.Errors {
			fmt.Printf("  - %s\n", err)
		}
	}

	if dryRun {
		fmt.Println("\n⚠️  DRY-RUN mode: no files were modified")
	} else {
		fmt.Println("\n✅ Migration completed")
	}
}
