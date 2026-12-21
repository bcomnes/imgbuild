package imgbuild

import (
	"bytes"
	"testing"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

func TestConfigSchemaV1ConformsToDraft202012(t *testing.T) {
	const draft = "https://json-schema.org/draft/2020-12/schema"

	value, err := jsonschema.UnmarshalJSON(bytes.NewReader(configSchemaV1))
	if err != nil {
		t.Fatalf("decode embedded schema: %v", err)
	}
	doc, ok := value.(map[string]any)
	if !ok {
		t.Fatalf("embedded schema must be a JSON object, got %T", value)
	}
	if got := doc["$schema"]; got != draft {
		t.Fatalf("$schema = %v, want %q", got, draft)
	}

	if got := doc["$id"]; got != ConfigSchemaV1URL {
		t.Fatalf("$id = %v, want %q", got, ConfigSchemaV1URL)
	}

	meta, err := jsonschema.NewCompiler().Compile(draft)
	if err != nil {
		t.Fatalf("compile bundled Draft 2020-12 meta-schema: %v", err)
	}
	if err := meta.Validate(doc); err != nil {
		t.Fatalf("embedded schema does not conform to Draft 2020-12: %v", err)
	}
}
