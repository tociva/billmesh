package apidocs

import (
	"reflect"
	"sort"
	"strings"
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

func TestOpenAPIHostedCheckoutPublishesAProviderNeutralExample(t *testing.T) {
	document := openAPIRoot(t)
	node := resolveReference(document, []string{"components", "schemas", "Checkout", "example"})
	if node == nil {
		t.Fatal("OpenAPI Checkout schema has no example")
	}
	var example map[string]string
	if err := node.Decode(&example); err != nil {
		t.Fatal(err)
	}
	want := []string{"cancel_url", "expires_at", "presentation", "success_url", "url"}
	got := make([]string, 0, len(example))
	for field := range example {
		got = append(got, field)
	}
	sort.Strings(got)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Checkout example fields = %v, want %v", got, want)
	}
	if example["presentation"] != "redirect" || !strings.HasPrefix(example["url"], "https://checkout.billme.sh/session/") {
		t.Fatalf("Checkout example is not the hosted redirect contract: %v", example)
	}
	for _, value := range example {
		lower := strings.ToLower(value)
		if strings.Contains(lower, "razorpay") || strings.Contains(lower, "stripe") {
			t.Fatalf("Checkout example exposes provider detail: %v", example)
		}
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

func TestOpenAPILegacyProviderCheckoutIsExplicitlyDeprecated(t *testing.T) {
	document := openAPIRoot(t)
	for _, operationPath := range [][]string{
		{"paths", "/v1/payments/orders", "post"},
		{"paths", "/v1/payments/{id}/confirm", "post"},
	} {
		node := resolveReference(document, operationPath)
		if node == nil {
			t.Fatalf("OpenAPI has no operation %v", operationPath)
		}
		var operation struct {
			Deprecated  bool   `yaml:"deprecated"`
			Description string `yaml:"description"`
		}
		if err := node.Decode(&operation); err != nil {
			t.Fatal(err)
		}
		if !operation.Deprecated || !strings.Contains(strings.ToLower(operation.Description), "hosted") {
			t.Fatalf("legacy operation is not clearly deprecated in favor of hosted checkout: %+v", operation)
		}
	}

	legacy := resolveReference(document, []string{"components", "schemas", "LegacyPaymentOrderCheckout"})
	if legacy == nil {
		t.Fatal("OpenAPI does not isolate the legacy provider checkout schema")
	}
	for _, field := range []string{"provider", "checkout_url", "client_config"} {
		if !mappingContainsKey(legacy, field) {
			t.Fatalf("legacy schema no longer describes compatibility field %q", field)
		}
	}
	current := resolveReference(document, []string{"components", "schemas", "Checkout"})
	for _, forbidden := range []string{"provider", "checkout_url", "client_config", "public_key", "order_id"} {
		if mappingContainsKey(current, forbidden) {
			t.Fatalf("current Checkout schema inherited legacy field %q", forbidden)
		}
	}
}

func TestOpenAPIPayablePollingSupportsConditionalRequests(t *testing.T) {
	document := openAPIRoot(t)
	for _, path := range []string{"/v1/subscription-transitions/{id}", "/v1/credit-pack-purchases/{id}"} {
		operation := resolveReference(document, []string{"paths", path, "get"})
		if operation == nil {
			t.Fatalf("OpenAPI has no GET %s", path)
		}
		references := collectReferences(operation)
		for _, required := range []string{"#/components/parameters/IfNoneMatch", "#/components/headers/ETag", "#/components/responses/NotModified"} {
			if !references[required] {
				t.Fatalf("GET %s lacks %s: %v", path, required, references)
			}
		}
	}
}

func TestOpenAPIPayableStatesAndFailureCodesAreProviderNeutral(t *testing.T) {
	document := openAPIRoot(t)
	for schemaName, want := range map[string][]string{
		"PayableStatus":      {"requires_payment", "processing", "completed", "failed", "cancelled", "expired"},
		"PayableFailureCode": {"checkout_unavailable", "checkout_expired", "checkout_cancelled", "payment_failed", "payment_processing_timeout", "payment_verification_failed", "provider_unavailable", "provider_invalid_response"},
	} {
		node := resolveReference(document, []string{"components", "schemas", schemaName})
		if node == nil {
			t.Fatalf("OpenAPI has no %s schema", schemaName)
		}
		var schema struct {
			Enum []string `yaml:"enum"`
		}
		if err := node.Decode(&schema); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(schema.Enum, want) {
			t.Fatalf("%s values = %v, want %v", schemaName, schema.Enum, want)
		}
		for _, value := range schema.Enum {
			if strings.Contains(value, "razorpay") || strings.Contains(value, "stripe") {
				t.Fatalf("%s exposes provider-specific value %q", schemaName, value)
			}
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
