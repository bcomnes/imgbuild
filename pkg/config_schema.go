package imgbuild

import (
	"bytes"
	_ "embed"
	"fmt"
	"sync"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

//go:embed schema/imgbuild-v1.schema.json
var configSchemaV1 []byte

var compileConfigSchemaV1 = sync.OnceValues(func() (*jsonschema.Schema, error) {
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(configSchemaV1))
	if err != nil {
		return nil, err
	}
	const resource = "imgbuild-v1.schema.json"
	compiler := jsonschema.NewCompiler()
	if err := compiler.AddResource(resource, doc); err != nil {
		return nil, err
	}
	return compiler.Compile(resource)
})

func checkConfigSchema(data []byte) error {
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(data))
	if err != nil {
		return err
	}
	schema, err := compileConfigSchemaV1()
	if err != nil {
		return fmt.Errorf("compile embedded schema: %w", err)
	}
	return schema.Validate(doc)
}
