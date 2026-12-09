package resource

import (
	"bytes"
	"errors"
	"fmt"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/bankai-tensei/go-keyway/tools/gen/internal/yamlfmt"
)

// appendOpenAPI appends the snippet's paths to the end of the spec's paths
// and its schemas to the end of components.schemas, through the yaml.v3
// Node API (existing order and comments are kept), and returns the spec in
// canonical form. Any path, schema or operationId that already exists is
// an error.
func appendOpenAPI(spec, snippet []byte) ([]byte, []string, error) {
	var doc yaml.Node
	if err := yaml.NewDecoder(bytes.NewReader(spec)).Decode(&doc); err != nil {
		return nil, nil, fmt.Errorf("%s: %w", SpecPath, err)
	}
	var add yaml.Node
	if err := yaml.Unmarshal(snippet, &add); err != nil {
		return nil, nil, fmt.Errorf("generator bug: OpenAPI template: %w", err)
	}
	root := docRoot(&doc)
	paths := mapValue(root, "paths")
	schemas := mapValue(mapValue(root, "components"), "schemas")
	if paths == nil || schemas == nil {
		return nil, nil, fmt.Errorf("%s: paths and components.schemas must exist (mappings)", SpecPath)
	}
	addPaths := mapValue(docRoot(&add), "paths")
	addSchemas := mapValue(docRoot(&add), "schemas")

	var errs []error
	ops := operationIDs(paths)
	componentTypes := typedComponents(mapValue(root, "components"))
	var newPaths, newSchemas []string
	for i := 0; i+1 < len(addPaths.Content); i += 2 {
		key := addPaths.Content[i].Value
		newPaths = append(newPaths, key)
		if mapValue(paths, key) != nil {
			errs = append(errs, fmt.Errorf("%s: path %s already exists", SpecPath, key))
		}
		for id := range operationIDs(&yaml.Node{Kind: yaml.MappingNode, Content: addPaths.Content[i : i+2]}) {
			if where, ok := ops[id]; ok {
				errs = append(errs, fmt.Errorf("%s: operationId %s already exists (%s)", SpecPath, id, where))
			}
		}
	}
	for i := 0; i+1 < len(addSchemas.Content); i += 2 {
		key := addSchemas.Content[i].Value
		newSchemas = append(newSchemas, key)
		if mapValue(schemas, key) != nil {
			errs = append(errs, fmt.Errorf("%s: schema components.schemas.%s already exists", SpecPath, key))
		} else if where, ok := componentTypes[typeName(key)]; ok {
			errs = append(errs, fmt.Errorf("%s: schema %s would generate the Go type %s, which %s already generates (oapi-codegen names a type after every component); choose another resource name or pass --singular", SpecPath, key, typeName(key), where))
		}
	}
	if err := errors.Join(errs...); err != nil {
		return nil, nil, err
	}
	paths.Content = append(paths.Content, addPaths.Content...)
	schemas.Content = append(schemas.Content, addSchemas.Content...)
	out, err := yamlfmt.Encode(&doc)
	if err != nil {
		return nil, nil, err
	}
	changes := []string{
		"append paths " + strings.Join(newPaths, ", "),
		"append components.schemas " + strings.Join(newSchemas, ", "),
	}
	return out, changes, nil
}

// typedSections are the components sections, besides schemas, whose keys
// oapi-codegen turns into Go types of the same name (components.parameters
// Cursor → type Cursor, components.responses BadRequest → type BadRequest).
var typedSections = []string{"parameters", "responses", "requestBodies"}

// typedComponents maps the Go type name of every key in typedSections to
// "components.<section>.<key>".
func typedComponents(components *yaml.Node) map[string]string {
	types := map[string]string{}
	for _, section := range typedSections {
		m := mapValue(components, section)
		if m == nil {
			continue
		}
		for i := 0; i+1 < len(m.Content); i += 2 {
			key := m.Content[i].Value
			types[typeName(key)] = "components." + section + "." + key
		}
	}
	return types
}

// typeName is the Go type name oapi-codegen gives a component key: the key
// with its first letter upper-cased (the keys here are already Go-like).
func typeName(key string) string {
	if key == "" {
		return key
	}
	return strings.ToUpper(key[:1]) + key[1:]
}

func docRoot(doc *yaml.Node) *yaml.Node {
	if doc.Kind == yaml.DocumentNode && len(doc.Content) == 1 {
		return doc.Content[0]
	}
	return doc
}

// mapValue returns the value of key in mapping m, or nil.
func mapValue(m *yaml.Node, key string) *yaml.Node {
	if m == nil || m.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return m.Content[i+1]
		}
	}
	return nil
}

// operationIDs maps every operationId under paths to "METHOD path".
func operationIDs(paths *yaml.Node) map[string]string {
	ids := map[string]string{}
	for i := 0; i+1 < len(paths.Content); i += 2 {
		item := paths.Content[i+1]
		if item.Kind != yaml.MappingNode {
			continue
		}
		for j := 0; j+1 < len(item.Content); j += 2 {
			if id := mapValue(item.Content[j+1], "operationId"); id != nil {
				ids[id.Value] = strings.ToUpper(item.Content[j].Value) + " " + paths.Content[i].Value
			}
		}
	}
	return ids
}
