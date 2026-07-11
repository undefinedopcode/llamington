package symbolextractor

import (
	"strings"
	"testing"
)

func names(s *Symbol) []string {
	if s == nil {
		return nil
	}
	var out []string
	for _, c := range s.Children {
		out = append(out, c.Name)
	}
	return out
}

func TestJSONTopLevelKeys(t *testing.T) {
	src := `{
	  "name": "ollama-acp",
	  "version": "1.0.0",
	  "scripts": { "build": "go build", "test": "go test" },
	  "deps": ["a", "b"]
	}`
	tree, err := BuildSymbolTree([]rune(src), LangJSON)
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	got := names(tree)
	want := []string{"name", "version", "scripts", "deps"}
	if len(got) != len(want) {
		t.Fatalf("keys = %v, want %v", got, want)
	}
	for i, w := range want {
		if got[i] != w {
			t.Errorf("key[%d] = %q, want %q", i, got[i], w)
		}
	}
	// scripts should be tagged as object.
	for _, c := range tree.Children {
		if c.Name == "scripts" && c.DataType != "object" {
			t.Errorf("scripts dataType = %q, want object", c.DataType)
		}
	}
}

func TestJSONInvalidReturnsEmpty(t *testing.T) {
	tree, err := BuildSymbolTree([]rune("{not json"), LangJSON)
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	if len(tree.Children) != 0 {
		t.Errorf("expected no children for invalid JSON, got %d", len(tree.Children))
	}
}

func TestYAMLTopLevelKeys(t *testing.T) {
	src := `name: app
version: 1.2.3
list:
  - one
  - two
nested:
  key: val
# comment line
`
	tree, err := BuildSymbolTree([]rune(src), LangYAML)
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	got := names(tree)
	// list and nested are block (nested=true); name/version are scalar.
	want := []string{"name", "version", "list", "nested"}
	if len(got) != len(want) {
		t.Fatalf("keys = %v, want %v", got, want)
	}
	for _, w := range want {
		found := false
		for _, g := range got {
			if g == w {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("missing key %q in %v", w, got)
		}
	}
}

func TestCSSSelectorsAndAtRules(t *testing.T) {
	src := `.btn { color: red; }
@media (max-width: 600px) {
  .container { width: 100%; }
}
#main { display: block; }`
	tree, err := BuildSymbolTree([]rune(src), LangCSS)
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	got := names(tree)
	// Expect top-level .btn, #main, and the @media container.
	found := map[string]bool{}
	for _, n := range got {
		found[n] = true
	}
	if !found[".btn"] {
		t.Errorf("missing .btn selector in %v", got)
	}
	if !found["#main"] {
		t.Errorf("missing #main selector in %v", got)
	}
	if !found["@media (max-width: 600px)"] {
		t.Errorf("missing @media container in %v", got)
	}
}

func TestRubyClassesModulesMethods(t *testing.T) {
	src := `module App
  class Foo
    def bar
      puts 1
    end
  end
end
def standalone; end
`
	tree, err := BuildSymbolTree([]rune(src), LangRuby)
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	// Top-level: module App and def standalone.
	top := names(tree)
	hasApp, hasStandalone := false, false
	for _, n := range top {
		if n == "App" {
			hasApp = true
		}
		if n == "standalone" {
			hasStandalone = true
		}
	}
	if !hasApp {
		t.Errorf("missing module App in %v", top)
	}
	if !hasStandalone {
		t.Errorf("missing standalone method in %v", top)
	}
	// App should contain class Foo, which should contain def bar.
	var app, foo *Symbol
	for _, c := range tree.Children {
		if c.Name == "App" {
			app = c
		}
	}
	if app == nil {
		t.Fatal("App scope not found")
	}
	for _, c := range app.Children {
		if c.Name == "Foo" {
			foo = c
		}
	}
	if foo == nil {
		t.Fatal("Foo class not found under App")
	}
	foundBar := false
	for _, c := range foo.Children {
		if c.Name == "bar" {
			foundBar = true
		}
	}
	if !foundBar {
		t.Errorf("missing bar method under Foo")
	}
}

func TestRustItems(t *testing.T) {
	src := `mod models;
const MAX: u32 = 10;
pub struct Point { x: f64, y: f64 }
enum Color { Red, Green }
trait Draw { fn draw(&self); }
impl Point {
  pub fn new() -> Point { Point { x: 0.0, y: 0.0 } }
}
pub fn main() {}
`
	tree, err := BuildSymbolTree([]rune(src), LangRust)
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	top := names(tree)
	want := []string{"models", "MAX", "Point", "Color", "Draw", "impl Point", "main"}
	for _, w := range want {
		found := false
		for _, n := range top {
			if n == w {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("missing %q in top-level %v", w, top)
		}
	}
	// impl Point should contain the new method.
	for _, c := range tree.Children {
		if strings.HasPrefix(c.Name, "impl") && strings.Contains(c.Name, "Point") {
			hasNew := false
			for _, m := range c.Children {
				if m.Name == "new" {
					hasNew = true
				}
			}
			if !hasNew {
				t.Errorf("impl Point missing new() method, children: %v", names(c))
			}
		}
	}
}

func TestJavaTypesAndMethods(t *testing.T) {
	src := `public class Main {
  public static void main(String[] args) { }
  private int helper() { return 1; }
}
interface Runnable { void run(); }
enum Dir { NORTH, SOUTH }`
	tree, err := BuildSymbolTree([]rune(src), LangJava)
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	top := names(tree)
	for _, w := range []string{"Main", "Runnable", "Dir"} {
		found := false
		for _, n := range top {
			if n == w {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("missing %q in %v", w, top)
		}
	}
	// Main should contain main and helper.
	for _, c := range tree.Children {
		if c.Name == "Main" {
			methods := names(c)
			hasMain, hasHelper := false, false
			for _, m := range methods {
				if m == "main" {
					hasMain = true
				}
				if m == "helper" {
					hasHelper = true
				}
			}
			if !hasMain || !hasHelper {
				t.Errorf("Main methods = %v, want main+helper", methods)
			}
		}
	}
}

func TestCFunctionsAndStructs(t *testing.T) {
	src := `#include <stdio.h>
typedef int myint;
struct point { int x; int y; };
enum color { RED, GREEN };
static int add(int a, int b) { return a + b; }
int main(void) { return 0; }`
	tree, err := BuildSymbolTree([]rune(src), LangC)
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	top := names(tree)
	for _, w := range []string{"myint", "point", "color", "add", "main"} {
		found := false
		for _, n := range top {
			if n == w {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("missing %q in %v", w, top)
		}
	}
}

func TestCppClassAndNamespace(t *testing.T) {
	src := `namespace app {
  class Engine {
  public:
    Engine();
    void start();
  };
}
template<typename T> struct Box { T v; };`
	tree, err := BuildSymbolTree([]rune(src), LangCPP)
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	// namespace app should be a top-level container holding class Engine.
	var ns *Symbol
	for _, c := range tree.Children {
		if c.Name == "app" {
			ns = c
		}
	}
	if ns == nil {
		t.Fatalf("missing namespace app in %v", names(tree))
	}
	hasEngine := false
	for _, c := range ns.Children {
		if c.Name == "Engine" {
			hasEngine = true
		}
	}
	if !hasEngine {
		t.Errorf("namespace app missing class Engine, children: %v", names(ns))
	}
}

func TestHTMLHeadingsAndIDs(t *testing.T) {
	src := `<html>
<head><title>My Page</title></head>
<body>
<h1>Welcome</h1>
<h2>Section</h2>
<div id="hero">Hi</div>
</body>
</html>`
	tree, err := BuildSymbolTree([]rune(src), LangHTML)
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	// Collect all symbol names anywhere in the tree.
	all := allNames(tree)
	joined := strings.Join(all, "|")
	if !strings.Contains(joined, "title: My Page") {
		t.Errorf("missing title symbol in %v", all)
	}
	if !strings.Contains(joined, "Welcome") {
		t.Errorf("missing h1 Welcome in %v", all)
	}
	if !strings.Contains(joined, "Section") {
		t.Errorf("missing h2 Section in %v", all)
	}
	if !strings.Contains(joined, "#hero") {
		t.Errorf("missing #hero anchor in %v", all)
	}
}

// allNames collects all symbol names recursively (depth-first).
func allNames(s *Symbol) []string {
	if s == nil {
		return nil
	}
	var out []string
	out = append(out, s.Name)
	for _, c := range s.Children {
		out = append(out, allNames(c)...)
	}
	return out
}
