package apidocs

import (
	"reflect"
	"sort"
	"testing"

	"gopkg.in/yaml.v3"
)

type hostedCheckoutSchema struct {
	Type                 string               `yaml:"type"`
	AdditionalProperties bool                 `yaml:"additionalProperties"`
	Required             []string             `yaml:"required"`
	Properties           map[string]yaml.Node `yaml:"properties"`
}

func TestOpenAPIHostedCheckoutHasExactProviderNeutralShape(t *testing.T) {
	document := openAPIRoot(t)
	node := resolveReference(document, []string{"components", "schemas", "Checkout"})
	if node == nil {
		t.Fatal("OpenAPI has no Checkout schema")
	}
	var schema hostedCheckoutSchema
	if err := node.Decode(&schema); err != nil {
		t.Fatal(err)
	}
	if schema.Type != "object" || schema.AdditionalProperties {
		t.Fatalf("Checkout schema must be a closed object: %+v", schema)
	}
	want := []string{"cancel_url", "expires_at", "presentation", "success_url", "url"}
	gotRequired := append([]string(nil), schema.Required...)
	sort.Strings(gotRequired)
	if !reflect.DeepEqual(gotRequired, want) {
		t.Fatalf("Checkout required fields = %v, want %v", gotRequired, want)
	}
	gotProperties := make([]string, 0, len(schema.Properties))
	for name := range schema.Properties {
		gotProperties = append(gotProperties, name)
	}
	sort.Strings(gotProperties)
	if !reflect.DeepEqual(gotProperties, want) {
		t.Fatalf("Checkout properties = %v, want %v", gotProperties, want)
	}
	var presentation struct {
		Type  string `yaml:"type"`
		Const string `yaml:"const"`
	}
	presentationNode := schema.Properties["presentation"]
	if err := presentationNode.Decode(&presentation); err != nil {
		t.Fatal(err)
	}
	if presentation.Type != "string" || presentation.Const != "redirect" {
		t.Fatalf("Checkout presentation = %+v", presentation)
	}
}

func TestOpenAPIPaidPurposesReferenceTheSameCheckoutSchema(t *testing.T) {
	document := openAPIRoot(t)
	for _, resource := range []string{"SubscriptionTransition", "CreditPackPurchase"} {
		node := resolveReference(document, []string{"components", "schemas", resource, "properties", "checkout"})
		if node == nil {
			t.Fatalf("OpenAPI %s has no checkout property", resource)
		}
		references := collectReferences(node)
		if !references["#/components/schemas/Checkout"] {
			t.Fatalf("OpenAPI %s does not reference the shared Checkout schema: %v", resource, references)
		}
	}
}

func TestOpenAPIHostedCheckoutContainsNoProviderFields(t *testing.T) {
	document := openAPIRoot(t)
	node := resolveReference(document, []string{"components", "schemas", "Checkout"})
	if node == nil {
		t.Fatal("OpenAPI has no Checkout schema")
	}
	for _, forbidden := range []string{"provider", "checkout_url", "client_config", "public_key", "order_id", "session_id", "callback"} {
		if mappingContainsKey(node, forbidden) {
			t.Fatalf("Checkout schema exposes forbidden provider field %q", forbidden)
		}
	}
}

func openAPIRoot(t *testing.T) *yaml.Node {
	t.Helper()
	var root yaml.Node
	if err := yaml.Unmarshal(Specification(), &root); err != nil {
		t.Fatal(err)
	}
	return root.Content[0]
}

func collectReferences(node *yaml.Node) map[string]bool {
	references := make(map[string]bool)
	var walk func(*yaml.Node)
	walk = func(current *yaml.Node) {
		if current.Kind == yaml.MappingNode {
			for index := 0; index < len(current.Content); index += 2 {
				key, value := current.Content[index], current.Content[index+1]
				if key.Value == "$ref" {
					references[value.Value] = true
				}
				walk(value)
			}
			return
		}
		for _, child := range current.Content {
			walk(child)
		}
	}
	walk(node)
	return references
}

func mappingContainsKey(node *yaml.Node, forbidden string) bool {
	if node.Kind == yaml.MappingNode {
		for index := 0; index < len(node.Content); index += 2 {
			key, value := node.Content[index], node.Content[index+1]
			if key.Value == forbidden {
				return true
			}
			if mappingContainsKey(value, forbidden) {
				return true
			}
		}
		return false
	}
	for _, child := range node.Content {
		if mappingContainsKey(child, forbidden) {
			return true
		}
	}
	return false
}
