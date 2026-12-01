package frontendcontractguard

// gopkg.go —— ★「Go 包级源码索引」 ★。
//
// ★★★ **★ 为什么需要它（★ L227 轮实测撞到的两个提取器缺口 ★）★★：
//
//	★ 缺口① **struct 定义在别的文件** ⇒ ★ 提取器查不到 ⇒ ★ 形状**空** ★
//	  ★ 实测锚点：★ `admin/usage_trend_v2.go#handleUsageTrendV2` 用的
//	  ★ `usageTrendModelsResponse`／`usageTrendSeriesResponse` **定义在
//	  ★ `admin/usage_trend_series.go`** ⇒ ★ 单文件查找**必然查不到** ⇒ ★ 形状空 ★
//	  ★ ⇒ ★ 后果：**派生出空形状** ⇒ ★ 前端声明的键全被算成「死声明」⇒ ★ **假阳** ★
//	★ 缺口② **委托目标在别的文件** ⇒ ★ `soleDelegate` 同样只看单文件 ⇒ ★ 跟不到 ★
//	★ ⇒ ⇒ ★ 两个缺口**同族**：★ 「结构信息不在本文件」 ★
//	★ ⇒ ⇒ ★ 本文件把「查找面」从**单文件**换成**整个包** ★
//	  ★ ★★ 语义（★ omitempty／嵌入内联／`json:"-"` ★）**完全沿用上游实现**、★ 不重写 ★★
//
// ★★★ **★ 为什么是「包」而不是「全仓」（★ 边界 ★）★★：
//
//	★ **包内**的类型定义 ⇒ ★ **可解析** ⇒ ★ 键集可提取 ★
//	★ **跨包**的类型（★ `pkg.Foo` ★）⇒ ★ **保守不取**（★ 沿上游既有边界 ★）
//	  ★ ⇒ ★ 「不判 ≠ 对」★ ★★ 跨包嵌入的键**仍然不在判域内** ★★

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// goPkgIndex 是一个 Go 包的源码索引（★ 文件集合 ＋ 跨文件查找 ★）。
type goPkgIndex struct {
	// files 是包内文件（★ 相对仓根路径 ⇒ AST ★）。
	files map[string]*ast.File
	// order 是稳定顺序（★ 让「同名类型」的取舍确定、★ 输出可复现 ★）。
	order []string
}

// newGoPkgIndex 建一个包的索引（★ 读该目录下全部非测试 .go 文件 ★）。
func newGoPkgIndex(root, dir string) (*goPkgIndex, error) {
	idx := &goPkgIndex{files: map[string]*ast.File{}}
	abs := filepath.Join(root, dir)
	entries, err := os.ReadDir(abs)
	if err != nil {
		return nil, fmt.Errorf("读包目录 %s：%w", dir, err)
	}
	var names []string
	for _, e := range entries {
		n := e.Name()
		if e.IsDir() || !strings.HasSuffix(n, ".go") || strings.HasSuffix(n, "_test.go") {
			continue
		}
		names = append(names, n)
	}
	sort.Strings(names)
	fset := token.NewFileSet()
	for _, n := range names {
		rel := n
		if dir != "" && dir != "." {
			rel = dir + "/" + n
		}
		b, err := os.ReadFile(filepath.Join(root, rel))
		if err != nil {
			continue
		}
		f, err := parser.ParseFile(fset, rel, b, parser.SkipObjectResolution)
		if err != nil {
			continue
		}
		idx.files[rel] = f
		idx.order = append(idx.order, rel)
	}
	if len(idx.files) == 0 {
		return nil, fmt.Errorf("包目录 %s 里没有可解析的 .go 文件", dir)
	}
	return idx, nil
}

// list 返回包内全部文件（★ 稳定顺序 ★）。
func (idx *goPkgIndex) list() []*ast.File {
	out := make([]*ast.File, 0, len(idx.order))
	for _, rel := range idx.order {
		out = append(out, idx.files[rel])
	}
	return out
}

// fileOf 返回某个相对路径对应的 AST（★ 不存在 ⇒ nil ★）。
func (idx *goPkgIndex) fileOf(rel string) *ast.File {
	return idx.files[rel]
}

// funcDeclOf 按名字找一个函数／方法（★ **跨文件** ★）。
//
// ★ 返回它所在的文件（★ 供「登记的文件对不对」核对 ★）★。
func (idx *goPkgIndex) funcDeclOf(name string) (*ast.File, *ast.FuncDecl) {
	for _, rel := range idx.order {
		f := idx.files[rel]
		for _, decl := range f.Decls {
			if d, ok := decl.(*ast.FuncDecl); ok && d.Name.Name == name && d.Body != nil {
				return f, d
			}
		}
	}
	return nil, nil
}

// declaresFunc 判断某个文件是否真的声明了该函数（★ 登记可信度核对 ★）。
func (idx *goPkgIndex) declaresFunc(rel, name string) bool {
	f := idx.fileOf(rel)
	if f == nil {
		return false
	}
	for _, decl := range f.Decls {
		if d, ok := decl.(*ast.FuncDecl); ok && d.Name.Name == name {
			return true
		}
	}
	return false
}
