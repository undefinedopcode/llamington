package symbolextractor

import (
	"encoding/json"
	"fmt"
	"os/exec"
	"strings"
)

// python.go uses the common Symbol and Position types from common.go

// Python AST parser script
const pythonParserScript = `
import ast
import json
import sys

class SymbolTreeBuilder(ast.NodeVisitor):
    def __init__(self, source):
        self.source = source
        self.lines = source.splitlines()
        self.current_class = None
        self.symbols = {}

    def build(self):
        tree = ast.parse(self.source)
        root = {
            'name': 'module',
            'type': 'module',
            'position': {'line': 1, 'column': 0},
            'end_pos': {'line': len(self.lines), 'column': len(self.lines[-1]) if self.lines else 0},
            'children': []
        }
        self.process_body(tree.body, root)
        return root

    def process_body(self, body, parent):
        for node in body:
            self.process_node(node, parent)

    def process_node(self, node, parent):
        if isinstance(node, ast.FunctionDef) or isinstance(node, ast.AsyncFunctionDef):
            self.process_function(node, parent)
        elif isinstance(node, ast.ClassDef):
            self.process_class(node, parent)
        elif isinstance(node, ast.Import):
            self.process_import(node, parent)
        elif isinstance(node, ast.ImportFrom):
            self.process_import_from(node, parent)
        elif isinstance(node, ast.Assign):
            self.process_assign(node, parent)
        elif isinstance(node, ast.AnnAssign):
            self.process_ann_assign(node, parent)
        elif hasattr(node, 'body'):
            # Process nested blocks (if, for, while, etc.)
            if isinstance(node, (ast.If, ast.For, ast.While, ast.With)):
                self.process_body(node.body, parent)
                if hasattr(node, 'orelse'):
                    self.process_body(node.orelse, parent)
            elif isinstance(node, ast.Try):
                self.process_body(node.body, parent)
                for handler in node.handlers:
                    self.process_body(handler.body, parent)
                self.process_body(node.orelse, parent)
                self.process_body(node.finalbody, parent)

    def process_function(self, node, parent):
        is_async = isinstance(node, ast.AsyncFunctionDef)
        is_method = parent['type'] == 'class'

        symbol = {
            'name': node.name,
            'type': 'method' if is_method else 'function',
            'position': {'line': node.lineno, 'column': node.col_offset},
            'end_pos': {'line': node.end_lineno or node.lineno, 'column': node.end_col_offset or 0},
            'children': [],
            'is_async': is_async
        }

        # Process decorators
        decorators = []
        for dec in node.decorator_list:
            if isinstance(dec, ast.Name):
                decorators.append(dec.id)
            elif isinstance(dec, ast.Attribute):
                decorators.append(dec.attr)
            elif isinstance(dec, ast.Call) and isinstance(dec.func, ast.Name):
                decorators.append(dec.func.id)

        if decorators:
            symbol['decorators'] = decorators
            if 'property' in decorators:
                symbol['type'] = 'property'
            if 'staticmethod' in decorators:
                symbol['is_static'] = True
            if 'classmethod' in decorators:
                symbol['is_class'] = True

        # Extract docstring
        docstring = ast.get_docstring(node)
        if docstring:
            symbol['docstring'] = docstring

        # Process parameters
        for arg in node.args.args:
            param = {
                'name': arg.arg,
                'type': 'parameter',
                'position': {'line': arg.lineno, 'column': arg.col_offset}
            }
            symbol['children'].append(param)

        if node.args.vararg:
            param = {
                'name': '*' + node.args.vararg.arg,
                'type': 'parameter',
                'position': {'line': node.args.vararg.lineno, 'column': node.args.vararg.col_offset}
            }
            symbol['children'].append(param)

        if node.args.kwarg:
            param = {
                'name': '**' + node.args.kwarg.arg,
                'type': 'parameter',
                'position': {'line': node.args.kwarg.lineno, 'column': node.args.kwarg.col_offset}
            }
            symbol['children'].append(param)

        # Process nested definitions
        self.process_body(node.body, symbol)

        parent['children'].append(symbol)

    def process_class(self, node, parent):
        symbol = {
            'name': node.name,
            'type': 'class',
            'position': {'line': node.lineno, 'column': node.col_offset},
            'end_pos': {'line': node.end_lineno or node.lineno, 'column': node.end_col_offset or 0},
            'children': []
        }

        # Process decorators
        decorators = []
        for dec in node.decorator_list:
            if isinstance(dec, ast.Name):
                decorators.append(dec.id)
            elif isinstance(dec, ast.Attribute):
                decorators.append(dec.attr)

        if decorators:
            symbol['decorators'] = decorators

        # Extract docstring
        docstring = ast.get_docstring(node)
        if docstring:
            symbol['docstring'] = docstring

        # Process class body
        old_class = self.current_class
        self.current_class = symbol
        self.process_body(node.body, symbol)
        self.current_class = old_class

        parent['children'].append(symbol)

    def process_import(self, node, parent):
        for alias in node.names:
            name = alias.asname if alias.asname else alias.name
            symbol = {
                'name': name,
                'type': 'import',
                'position': {'line': node.lineno, 'column': node.col_offset}
            }
            parent['children'].append(symbol)

    def process_import_from(self, node, parent):
        for alias in node.names:
            name = alias.asname if alias.asname else alias.name
            symbol = {
                'name': name,
                'type': 'import',
                'position': {'line': node.lineno, 'column': node.col_offset}
            }
            parent['children'].append(symbol)

    def process_assign(self, node, parent):
        for target in node.targets:
            self.process_assign_target(target, parent, node)

    def process_ann_assign(self, node, parent):
        self.process_assign_target(node.target, parent, node)

    def process_assign_target(self, target, parent, node):
        if isinstance(target, ast.Name):
            # Global or class variable
            var_type = 'class_var' if parent['type'] == 'class' else 'global_var'
            if parent['type'] in ['function', 'method']:
                return  # Skip local variables

            symbol = {
                'name': target.id,
                'type': var_type,
                'position': {'line': target.lineno, 'column': target.col_offset}
            }
            parent['children'].append(symbol)

        elif isinstance(target, ast.Attribute):
            # Check for self.attribute (instance variables)
            if isinstance(target.value, ast.Name) and target.value.id == 'self':
                if self.current_class and parent['type'] == 'method':
                    # Add instance variable to the class
                    inst_var = {
                        'name': target.attr,
                        'type': 'instance_var',
                        'position': {'line': target.lineno, 'column': target.col_offset}
                    }
                    # Check if not already added
                    if not any(c['name'] == inst_var['name'] and c['type'] == 'instance_var'
                              for c in self.current_class['children']):
                        self.current_class['children'].append(inst_var)

if __name__ == '__main__':
    source = sys.stdin.read()
    builder = SymbolTreeBuilder(source)
    tree = builder.build()
    print(json.dumps(tree))
`

// BuildPythonSymbolTree parses Python source code and builds a hierarchical symbol tree
func BuildPythonSymbolTree(source []rune) (*Symbol, error) {
	// Convert runes to string
	sourceStr := string(source)

	// Execute Python script with source as input
	cmd := exec.Command("python3", "-c", pythonParserScript)
	cmd.Stdin = strings.NewReader(sourceStr)

	output, err := cmd.Output()
	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			return nil, fmt.Errorf("python parser failed: %s", exitErr.Stderr)
		}
		return nil, fmt.Errorf("failed to execute python parser: %w", err)
	}

	// Parse JSON output
	var root Symbol
	if err := json.Unmarshal(output, &root); err != nil {
		return nil, fmt.Errorf("failed to parse JSON output: %w", err)
	}

	// Set language for entire tree
	root.SetLanguage(LangPython)

	return &root, nil
}
