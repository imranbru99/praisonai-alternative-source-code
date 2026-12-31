package sheet

import (
	"encoding/json"
	"strconv"
	"strings"
)

// Schema describes the file for editors that understand JSON schema. It is made from the same list the checker uses.
func Schema() []byte {
	type obj = map[string]any
	defs := obj{}
	var kind func(k Key) obj
	kind = func(k Key) obj {
		t, arg, _ := strings.Cut(k.Type, ":")
		o := obj{"description": k.Help}
		switch t {
		case "one":
			o["allOf"] = []obj{{"$ref": "#/$defs/" + arg}}
		case "map":
			o["type"] = "object"
			if arg != "any" {
				o["additionalProperties"] = obj{"$ref": "#/$defs/" + arg}
			}
		case "word":
			o["enum"] = strings.Split(arg, "|")
		case "number", "decimal":
			o["type"] = map[string]string{"number": "integer", "decimal": "number"}[t]
			lo, hi, _ := strings.Cut(arg, "-")
			o["minimum"], _ = strconv.Atoi(lo)
			o["maximum"], _ = strconv.Atoi(hi)
		case "money":
			o["type"], o["minimum"], o["maximum"] = "number", 0, 1000
		case "flag":
			o["type"] = "boolean"
		case "list":
			o["type"], o["items"] = "array", obj{"type": "string"}
		case "any":
			o["type"] = []string{"string", "number", "boolean"}
		default:
			o["type"] = "string"
		}
		return o
	}
	part := func(ks []Key) obj {
		props, must := obj{}, []string{}
		for _, k := range ks {
			props[k.Name] = kind(k)
			if k.Must {
				must = append(must, k.Name)
			}
		}
		o := obj{"type": "object", "properties": props, "additionalProperties": false}
		if len(must) > 0 {
			o["required"] = must
		}
		return o
	}
	for n, ks := range Keys {
		if n != "sheet" {
			defs[n] = part(ks)
		}
	}
	in := defs["input"].(obj)
	in["type"] = []string{"object", "null"}
	tools := []any{}
	for _, t := range Tools {
		w := part(t.Args)
		tools = append(tools, obj{"if": obj{"properties": obj{"use": obj{"const": t.Name}}, "required": []string{"use"}}, "then": obj{"properties": obj{"with": w}}})
	}
	task := defs["task"].(obj)
	task["allOf"] = tools
	task["properties"].(obj)["use"].(obj)["enum"] = ToolNames()
	task["oneOf"] = []obj{{"required": []string{"do", "agent"}}, {"required": []string{"use"}}, {"required": []string{"text"}}}
	defs["agent"].(obj)["properties"].(obj)["tools"].(obj)["items"] = obj{"enum": ToolNames()}
	top := part(Keys["sheet"])
	top["$schema"], top["title"], top["$defs"] = "https://json-schema.org/draft/2020-12/schema", "Callsheet", defs
	b, err := json.MarshalIndent(top, "", "  ")
	if err != nil {
		panic(err)
	}
	return append(b, '\n')
}
