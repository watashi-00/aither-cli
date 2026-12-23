package extension

import (
	"strings"
	"testing"
)

func TestParseFunctionsDeclaration(t *testing.T) {
	functions, err := ParseFunctions([]byte(`-- Typed declaration, parsed as data.
return {
    run = {
        description = "Run \"now\"\nplease",
        params = {
            message = { type = "string", optional = true },
            count = "number",
            verbose = "boolean",
            tags = { type = "array", items = "string" },
            labels = { type = "map", values = { type = "number", optional = true } },
            target = {
                type = "table",
                fields = {
                    id = "string",
                    weight = { type = "number", optional = true },
                },
            },
        },
        returns = {
            type = "table",
            fields = { message = "string", ok = "boolean" },
        },
    },
    ['ping'] = {
        description = [[Check liveness]],
        returns = "boolean",
    },
}
`))
	if err != nil {
		t.Fatal(err)
	}
	if len(functions) != 2 || functions[0].Name != "run" || functions[1].Name != "ping" {
		t.Fatalf("functions = %+v", functions)
	}
	run := functions[0]
	if run.Description != "Run \"now\"\nplease" {
		t.Fatalf("description = %q", run.Description)
	}
	if len(run.Params) != 6 || run.Params[0].Name != "message" || !run.Params[0].Type.Optional {
		t.Fatalf("params = %+v", run.Params)
	}
	want := "run(message?: string, count: number, verbose: boolean, " +
		"tags: array<string>, labels: map<number?>, " +
		"target: table{id: string, weight?: number}) -> " +
		"table{message: string, ok: boolean}"
	if got := run.Signature(); got != want {
		t.Fatalf("signature = %q, want %q", got, want)
	}
	if got := functions[1].Signature(); got != "ping() -> boolean" {
		t.Fatalf("signature = %q", got)
	}
	if functions[1].Description != "Check liveness" {
		t.Fatalf("description = %q", functions[1].Description)
	}
}

func TestParseFunctionsRejectsInvalidDeclarations(t *testing.T) {
	cases := map[string]string{
		"empty":               `return {}`,
		"not a table":         `return "run"`,
		"trailing content":    `return {} print("x")`,
		"executes nothing":    `return { run = { returns = compute() } }`,
		"identifier value":    `return { run = { returns = string } }`,
		"bad function name":   `return { ["bad-name"] = { returns = "string" } }`,
		"positional function": `return { { returns = "string" } }`,
		"duplicate function": `return {
			run = { returns = "string" },
			run = { returns = "number" },
		}`,
		"unknown function key": `return { run = { returns = "string", async = true } }`,
		"missing returns":      `return { run = { params = {} } }`,
		"description not text": `return { run = { description = 3, returns = "string" } }`,
		"positional param":     `return { run = { params = { "string" }, returns = "string" } }`,
		"unknown type":         `return { run = { returns = "date" } }`,
		"shorthand table":      `return { run = { returns = "table" } }`,
		"shorthand array":      `return { run = { params = { xs = "array" }, returns = "string" } }`,
		"type table no type":   `return { run = { returns = { optional = true } } }`,
		"unknown type key":     `return { run = { returns = { type = "string", format = "uuid" } } }`,
		"optional not bool":    `return { run = { returns = { type = "string", optional = "yes" } } }`,
		"array without items":  `return { run = { returns = { type = "array" } } }`,
		"map without values":   `return { run = { returns = { type = "map" } } }`,
		"fields on scalar":     `return { run = { returns = { type = "string", fields = {} } } }`,
		"items on table":       `return { run = { returns = { type = "table", items = "string" } } }`,
		"bad field name":       `return { run = { returns = { type = "table", fields = { ["a-b"] = "string" } } } }`,
		"unterminated string":  `return { run = { description = "oops, returns = "string" } }`,
		"unterminated table":   `return { run = { returns = "string" }`,
		"missing separator":    `return { run = { returns = "string" } ping = { returns = "string" } }`,
		"bad escape":           `return { run = { description = "bad \q", returns = "string" } }`,
	}
	for name, content := range cases {
		if _, err := ParseFunctions([]byte(content)); err == nil {
			t.Fatalf("%s: ParseFunctions should fail", name)
		}
	}
}

func TestParseFunctionsErrorNamesTheFunction(t *testing.T) {
	_, err := ParseFunctions([]byte(
		`return { search = { params = { limit = "int" }, returns = "string" } }`))
	if err == nil || !strings.Contains(err.Error(), `function "search" params.limit`) ||
		!strings.Contains(err.Error(), `unknown type "int"`) {
		t.Fatalf("error = %v", err)
	}
}

func TestParseFunctionsAcceptsNumbersAndCommentsInLiteral(t *testing.T) {
	// Numbers and booleans are valid literal values even where the
	// declaration schema later rejects them; comments and semicolons
	// are table syntax, not content.
	_, err := ParseFunctions([]byte("return {\n" +
		"  -- a comment\n" +
		"  run = { description = 'x'; returns = { type = \"array\"; items = \"number\" } };\n" +
		"};"))
	if err != nil {
		t.Fatal(err)
	}
}

func TestParseFunctionsIntegerBounds(t *testing.T) {
	functions, err := ParseFunctions([]byte(
		`return { config = { returns = { type = "table", fields = {
			port = { type = "integer", min = 1, max = 65535 },
			ratio = { type = "float", optional = true }
		} } } }`))
	if err != nil {
		t.Fatal(err)
	}
	fields := functions[0].Returns.Fields
	if fields[0].Type.Min == nil || *fields[0].Type.Min != 1 ||
		fields[0].Type.Max == nil || *fields[0].Type.Max != 65535 {
		t.Fatalf("port bounds = %+v", fields[0].Type)
	}
	if _, err := ParseFunctions([]byte(
		`return { run = { params = { n = { type = "integer", min = 1.5 } } } }`)); err == nil {
		t.Fatal("fractional integer bound should fail")
	}
}

func TestParseFunctionsExplicitTypeName(t *testing.T) {
	functions, err := ParseFunctions([]byte(`return {
		record = {
			params = {
				cost = {
					type = "table",
					name = "EventCost",
					fields = { amount = "float" }
				}
			},
			returns = "boolean"
		}
	}`))
	if err != nil {
		t.Fatal(err)
	}
	cost := functions[0].Params[0].Type
	if cost.Name != "EventCost" {
		t.Fatalf("explicit name = %q, want EventCost", cost.Name)
	}
	if got := functions[0].Signature(); got != "record(cost: EventCost) -> boolean" {
		t.Fatalf("signature = %q", got)
	}
}

func TestParseFunctionsConcatenatedDescription(t *testing.T) {
	functions, err := ParseFunctions([]byte(`return {
		render = {
			description = "Render the aggregated metrics as Prometheus text "
				.. "exposition for the host application to serve.",
			params = {},
			returns = "string"
		}
	}`))
	if err != nil {
		t.Fatal(err)
	}
	want := "Render the aggregated metrics as Prometheus text " +
		"exposition for the host application to serve."
	if functions[0].Description != want {
		t.Fatalf("description = %q, want %q", functions[0].Description, want)
	}
}

func TestParseFunctionsRejectsKeywordAndConflictingTypeNames(t *testing.T) {
	for name, content := range map[string]string{
		"keyword function": `return { ["end"] = { returns = "string" } }`,
		"keyword param": `return { run = {
			params = { ["local"] = "string" }, returns = "string" } }`,
		"conflicting explicit type": `return { run = {
			params = {
				cost = { type = "table", name = "Cost" },
				other = { type = "table", name = "Cost",
					fields = { amount = "float" } }
			},
			returns = "string"
		} }`,
	} {
		if _, err := ParseFunctions([]byte(content)); err == nil {
			t.Fatalf("%s: ParseFunctions should fail", name)
		}
	}
	functions, err := ParseFunctions([]byte(`return { run = {
		params = { port = { type = "integer", min = 1, max = 65535 } },
		returns = { type = "float", max = 1.5 }
	} }`))
	if err != nil {
		t.Fatal(err)
	}
	if got := functions[0].Signature(); got !=
		"run(port: integer[1..65535]) -> float[..1.5]" {
		t.Fatalf("signature = %q", got)
	}
}
