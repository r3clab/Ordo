package schema

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/r3clab/Ordo/internal/image"
	"github.com/r3clab/Ordo/internal/server"
)

func validator(t *testing.T, name string) func(string) error {
	t.Helper()
	s, err := build(name)
	if err != nil {
		t.Fatal(err)
	}
	resolved, err := s.Resolve(nil)
	if err != nil {
		t.Fatal(err)
	}
	return func(document string) error {
		var instance any
		if err := json.Unmarshal([]byte(document), &instance); err != nil {
			t.Fatal(err)
		}
		return resolved.Validate(instance)
	}
}

func TestRequestSchemaMatchesValidation(t *testing.T) {
	validate := validator(t, "request")
	base := `"out":"/results/grep-1","resources":{"cores":2,"memory_mib":4096}`
	for _, valid := range []string{
		`{` + base + `,"image":"/nix/store/x.drv^*","args":["--max-time","1h"],"env":{"MODE":"eval"},"network":"egress","services":{"model":8317},"timeout_seconds":3600,"retry":{"task":2,"infrastructure":0},"tags":["l40s"]}`,
		`{` + base + `,"image":"/src#images.grep","secrets":["TOKEN"],"inputs":{"corpus":"/data"}}`,
		`{` + base + `,"image":"/src#x","entrypoint":["wrap",""],"workdir":"/outputs","network":{"allow":["pypi.org","files.pythonhosted.org"]}}`,
		`{` + base + `,"image":"/src#x","network":"none","services":{}}`,
		`{` + base + `,"image":"docker://registry:5000/org/eval:v1","disable_aslr":true}`,
		`{"image":"/src#x","resources":{"cores":1,"memory_mib":1}}`,
	} {
		if err := validate(valid); err != nil {
			t.Errorf("rejected %s: %v", valid, err)
		}
		var r server.Request
		if err := json.Unmarshal([]byte(valid), &r); err != nil || r.Validate() != nil {
			t.Errorf("the schema accepts what Go rejects: %s: %v %v", valid, err, r.Validate())
		}
	}
	for _, invalid := range []string{
		`{"resources":{"cores":1,"memory_mib":1}}`,
		`{` + base + `,"image":"/src#x","color":"red"}`,
		`{` + base + `,"image":{"nix":"/src#x"}}`,
		`{` + base + `,"image":"--option"}`,
		`{` + base + `,"image":{}}`,
		`{` + base + `,"image":{"archive":"/image.tar","id":"sha256:` + strings.Repeat("a", 64) + `"}}`,
		`{` + base + `,"image":"/src#x","network":"host"}`,
		`{` + base + `,"image":"/src#x","network":{"allow":[]}}`,
		`{` + base + `,"image":"/src#x","network":{"allow":["PyPI.org"]}}`,
		`{` + base + `,"image":"/src#x","network":{"allow":["pypi.org","pypi.org"]}}`,
		`{` + base + `,"image":"/src#x","network":{"allow":["pypi.org"],"deny":["x.org"]}}`,
		`{` + base + `,"image":"/src#x","network":["pypi.org"]}`,
		`{` + base + `,"image":"/src#x","cap_add":["NET_ADMIN"]}`,
		`{` + base + `,"image":"/src#x","services":["model"]}`,
		`{` + base + `,"image":"/src#x","services":{"model":80}}`,
		`{` + base + `,"image":"/src#x","services":{"model":3128}}`,
		`{` + base + `,"image":"/src#x","services":{"bad name":8317}}`,
		`{` + base + `,"image":"/src#x","env":{"1BAD":"x"}}`,
		`{` + base + `,"image":"/src#x","env":{"NVIDIA_VISIBLE_DEVICES":"all"}}`,
		`{` + base + `,"image":"/src#x","secrets":{"TOKEN":"x"}}`,
		`{` + base + `,"image":"/src#x","secrets":["TOKEN","TOKEN"]}`,
		`{` + base + `,"image":"/src#x","secrets":["1BAD"]}`,
		`{` + base + `,"image":"/src#x","secrets":["NVIDIA_X"]}`,
		`{` + base + `,"image":"/src#x","retry":{"task":11}}`,
		`{` + base + `,"image":"/src#x","timeout_seconds":31536001}`,
		`{"out":"results","image":"/src#x","resources":{"cores":1,"memory_mib":1}}`,
		`{` + base + `,"image":"/src#x","inputs":{"corpus":"data"}}`,
		`{` + base + `,"image":"/src#x","steps":[{"image":"/src#x","resources":{"cores":1,"memory_mib":1}}]}`,
		`{"out":"/results/a"}`,
		`{"out":"/results/a","image":"/src#x","resources":{"cores":0,"memory_mib":1}}`,
		`{` + base + `,"image":"/src#x","tags":["l40s","l40s"]}`,
		`{` + base + `,"image":"/src#x","tags":["bad tag"]}`,
		`{` + base + `,"image":"/src#a\nb"}`,
		`{` + base + `,"image":"/` + strings.Repeat("x", image.MaxInstallableBytes) + `"}`,
		`{` + base + `,"image":"/src#x","env":{"MODE":"a\u0000b"}}`,
		`{` + base + `,"image":"/src#x","entrypoint":[]}`,
		`{` + base + `,"image":"/src#x","entrypoint":["","x"]}`,
		`{` + base + `,"image":"/src#x","workdir":"outputs"}`,
	} {
		if err := validate(invalid); err == nil {
			t.Errorf("accepted %s", invalid)
		}
		var r server.Request
		if err := server.DecodeJSON(strings.NewReader(invalid), &r); err == nil && r.Validate() == nil {
			t.Errorf("Go accepts what the schema rejects: %s", invalid)
		}
	}
}

func TestStepsSchemaRequiresImagesAndBoundsSteps(t *testing.T) {
	validate := validator(t, "request")
	step := `{"name":"klee","image":"/src#images.grep","resources":{"cores":1,"memory_mib":128}}`
	if err := validate(`{"out":"/results/a","steps":[` + step + `,{"image":"/src#x","resources":{"cores":4,"memory_mib":128}}]}`); err != nil {
		t.Fatal(err)
	}
	for _, invalid := range []string{
		`{"out":"/results/a","steps":[]}`,
		`{"out":"/results/a","steps":[` + strings.Repeat(step+`,`, server.MaxSteps) + step + `]}`,
		`{"out":"/results/a","steps":[{"resources":{"cores":1,"memory_mib":128}}]}`,
		`{"out":"/results/a","steps":[{"image":"/src#x"}]}`,
		`{"out":"/results/a","steps":[{"name":"bad name","image":"/src#x","resources":{"cores":1,"memory_mib":128}}]}`,
		`{"out":"/results/a","steps":[{"image":"/src#x","resources":{"cores":1,"memory_mib":128},"out":"/elsewhere"}]}`,
	} {
		if err := validate(invalid); err == nil {
			t.Errorf("accepted %s", invalid)
		}
	}
}

func TestGenerateIsStable(t *testing.T) {
	for _, name := range Names() {
		first, err := Generate(name)
		if err != nil {
			t.Fatal(err)
		}
		second, _ := Generate(name)
		if string(first) != string(second) || !json.Valid(first) {
			t.Fatalf("%s schema is not a stable JSON document", name)
		}
	}
	if _, err := Generate("job"); err == nil {
		t.Fatal("generated an unknown schema")
	}
}
