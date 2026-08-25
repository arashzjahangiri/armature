package parser

import "testing"

func parse(t *testing.T, path, source string) *Result {
	t.Helper()
	language, ok := ForPath(path)
	if !ok {
		t.Fatalf("no language registered for %s", path)
	}
	result, err := language.Extractor.Parse(path, []byte(source))
	if err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}
	return result
}

func findSymbol(result *Result, name string) (Symbol, bool) {
	for _, s := range result.Symbols {
		if s.Name == name {
			return s, true
		}
	}
	return Symbol{}, false
}

func hasCall(result *Result, name string) bool {
	for _, c := range result.Calls {
		if c.Name == name {
			return true
		}
	}
	return false
}

const csharpSource = `using System;
using MyApp.Services;

namespace MyApp
{
    public class OrderService
    {
        // A comment mentioning Ghost() must not become a call.
        private readonly string _label = @"verbatim ""quoted"" with Phantom( inside";

        public OrderService(string label)
        {
            _label = label;
        }

        public int Total(int a, int b = 2)
        {
            var sum = Add(a, b);
            return sum;
        }
    }
}
`

func TestCSharpExtraction(t *testing.T) {
	result := parse(t, "OrderService.cs", csharpSource)

	class, ok := findSymbol(result, "OrderService")
	if !ok {
		t.Fatal("class OrderService not found")
	}
	if class.Kind != KindClass {
		t.Errorf("OrderService kind = %s, want %s", class.Kind, KindClass)
	}

	total, ok := findSymbol(result, "Total")
	if !ok {
		t.Fatal("method Total not found")
	}
	// A default parameter value must not be mistaken for the body opener.
	if total.StartLine != 16 || total.BodyStart != 18 || total.EndLine != 20 {
		t.Errorf("Total span = %d/%d/%d, want 16/18/20", total.StartLine, total.BodyStart, total.EndLine)
	}
	if total.Parent != "OrderService" || total.Kind != KindMethod {
		t.Errorf("Total = %s in %q, want method in OrderService", total.Kind, total.Parent)
	}

	if !hasCall(result, "Add") {
		t.Error("call to Add was not recorded")
	}
	if hasCall(result, "Ghost") {
		t.Error("an identifier inside a comment became a call")
	}
	if hasCall(result, "Phantom") {
		t.Error("an identifier inside a verbatim string became a call")
	}

	if len(result.Imports) != 2 {
		t.Errorf("imports = %d, want 2", len(result.Imports))
	}
}

const pythonSource = `import os
from app.models import User


class Repo:
    """A docstring containing def ghost(): which is not code."""

    def __init__(self, db):
        self.db = db

    def find(self, uid):
        row = self.db.query(uid)
        return User(row)


def helper():
    return 1
`

func TestPythonExtraction(t *testing.T) {
	result := parse(t, "repo.py", pythonSource)

	if _, ok := findSymbol(result, "ghost"); ok {
		t.Error("a def inside a docstring became a symbol")
	}

	find, ok := findSymbol(result, "find")
	if !ok {
		t.Fatal("method find not found")
	}
	// The body ends at the last indented line, not at the blank lines after it.
	if find.StartLine != 11 || find.BodyStart != 12 || find.EndLine != 13 {
		t.Errorf("find span = %d/%d/%d, want 11/12/13", find.StartLine, find.BodyStart, find.EndLine)
	}
	if find.Parent != "Repo" {
		t.Errorf("find parent = %q, want Repo", find.Parent)
	}

	helper, ok := findSymbol(result, "helper")
	if !ok {
		t.Fatal("function helper not found")
	}
	if helper.Parent != "" {
		t.Errorf("helper parent = %q, want none", helper.Parent)
	}

	if len(result.Imports) != 2 {
		t.Errorf("imports = %d, want 2 (os, app.models)", len(result.Imports))
	}
}

const goSource = `package sample

import "strings"

// Trim removes spaces.
func Trim(s string) string {
	return strings.TrimSpace(s)
}

type Store struct {
	items []string
}

func (s *Store) Add(item string) {
	s.items = append(s.items, Trim(item))
}
`

func TestGoExtractionUsesRealSpans(t *testing.T) {
	result := parse(t, "sample.go", goSource)

	trim, ok := findSymbol(result, "Trim")
	if !ok {
		t.Fatal("Trim not found")
	}
	if trim.StartLine != 6 || trim.BodyStart != 7 || trim.EndLine != 8 {
		t.Errorf("Trim span = %d/%d/%d, want 6/7/8", trim.StartLine, trim.BodyStart, trim.EndLine)
	}

	add, ok := findSymbol(result, "Add")
	if !ok {
		t.Fatal("Add not found")
	}
	if add.Kind != KindMethod || add.Parent != "Store" {
		t.Errorf("Add = %s on %q, want method on Store", add.Kind, add.Parent)
	}
	if !hasCall(result, "Trim") {
		t.Error("call to Trim was not recorded")
	}
}

// TestGoFallsBackOnBrokenSource covers the case that matters most in an
// editor: a file that does not compile still has to be indexed.
func TestGoFallsBackOnBrokenSource(t *testing.T) {
	broken := "package sample\n\nfunc Works() int {\n\treturn 1\n}\n\nfunc Broken( {\n"
	result := parse(t, "broken.go", broken)
	if _, ok := findSymbol(result, "Works"); !ok {
		t.Error("the lexical fallback lost a valid function in a broken file")
	}
}

const typescriptSource = `import { Client } from "./client";

export class Gateway {
  private client: Client;

  async send(payload: string): Promise<void> {
    await this.client.post(payload);
  }
}

export const build = (name: string) => {
  return new Gateway();
};
`

func TestTypeScriptExtraction(t *testing.T) {
	result := parse(t, "gateway.ts", typescriptSource)

	if _, ok := findSymbol(result, "Gateway"); !ok {
		t.Error("class Gateway not found")
	}
	send, ok := findSymbol(result, "send")
	if !ok {
		t.Fatal("method send not found")
	}
	if send.Parent != "Gateway" {
		t.Errorf("send parent = %q, want Gateway", send.Parent)
	}
	if _, ok := findSymbol(result, "build"); !ok {
		t.Error("arrow function build not found")
	}
	if len(result.Imports) != 1 || result.Imports[0].Target != "./client" {
		t.Errorf("imports = %+v, want one ./client", result.Imports)
	}
}

// The C# shape that matters: a field type and a constructor parameter are the
// coupling, while the thing that looks most like a symbol - the invocation - is
// already covered by call extraction and must not be duplicated here.
func TestCSharpTypeRefsCoverInjectionButNotCalls(t *testing.T) {
	src := `namespace Domain;

using System.Threading.Tasks;

public class ExchangePackService
{
    private readonly ICurrencyTransactionService _transactions;
    private readonly ILogger<ExchangePackService> _logger;

    public ExchangePackService(ICurrencyTransactionService transactions)
    {
        _transactions = transactions;
    }

    public async Task<Balance> BuyAsync(PurchaseRequest request)
    {
        return await _transactions.ExecuteTransactionAsync(request);
    }
}
`

	result := parse(t, "ExchangePackService.cs", src)

	refs := map[string]bool{}
	for _, ref := range result.TypeRefs {
		refs[ref.Name] = true
	}

	for _, want := range []string{"ICurrencyTransactionService", "ILogger", "Balance", "PurchaseRequest"} {
		if !refs[want] {
			t.Errorf("type %s was not recorded as a reference", want)
		}
	}
	if refs["ExecuteTransactionAsync"] {
		t.Error("an invocation was recorded as a type reference as well as a call")
	}
}
