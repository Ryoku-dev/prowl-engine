// Package companion manages optional local companion embedding models that sit
// beside Prowl's bundled code model (potion-code-16M, compiled into the binary).
//
// A companion is a Model2Vec static model: a tokenizer vocabulary plus a
// token->vector lookup matrix. Embedding is tokenize, look up, mean-pool and
// normalize, run in pure Go by internal/embed with no inference runtime, so a
// companion costs only its matrix in memory and a few microseconds per text.
// Neural models (transformer graphs such as the Desert Ant Labs on-device
// family, or cross-encoders) need an inference runtime and are listed in the
// catalog for reference only; Prowl never downloads or executes them.
//
// Nothing here touches the network unless the operator runs an explicit
// install with the license accepted. Every installable file is pinned to an
// upstream revision, byte size, and SHA-256, and a loaded model is identified by
// the hash of its content, never by its path or name.
package companion

import "strings"

// Runtime names how a catalog model executes.
const (
	// RuntimeStatic is a Model2Vec static lookup model run by internal/embed.
	RuntimeStatic = "model2vec-static"
	// RuntimeNeural is a neural network that needs an inference runtime
	// (LiteRT/TFLite, ONNX Runtime, CoreML). Prowl cannot load these.
	RuntimeNeural = "neural"
)

// File is one pinned model file.
type File struct {
	Name   string `json:"name"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

// Entry describes a catalog model: where it comes from, its exact license, and
// the pinned bytes that make up an install.
type Entry struct {
	Name        string `json:"name"`
	Repo        string `json:"repo"`
	Revision    string `json:"revision"`
	Runtime     string `json:"runtime"`
	Purpose     string `json:"purpose"`
	License     string `json:"license"`
	LicenseURL  string `json:"license_url"`
	Dim         int    `json:"dim,omitempty"`
	Vocab       int    `json:"vocab,omitempty"`
	Bundled     bool   `json:"bundled,omitempty"`
	Installable bool   `json:"installable"`
	Files       []File `json:"files,omitempty"`
	Note        string `json:"note,omitempty"`
}

// SizeBytes is the total pinned size of the entry's files.
func (e Entry) SizeBytes() int64 {
	var n int64
	for _, f := range e.Files {
		n += f.Size
	}
	return n
}

// file returns the pinned file with the given name.
func (e Entry) file(name string) (File, bool) {
	for _, f := range e.Files {
		if f.Name == name {
			return f, true
		}
	}
	return File{}, false
}

const (
	matrixFile    = "model.safetensors"
	tokenizerFile = "tokenizer.json"
	configFile    = "config.json"
	manifestFile  = "manifest.json"
)

// bundledName is the catalog name of the model compiled into the binary.
const bundledName = "potion-code-16M"

// Catalog files are pinned to upstream content identities. Install and Verify
// check downloaded bytes rather than trusting a model name or mutable branch.
var catalog = []Entry{
	{
		Name: bundledName, Repo: "minishlab/potion-code-16M", Revision: "1b0ff71095656b23306542bbad34a09109673720",
		Runtime: RuntimeStatic, Purpose: "code retrieval (default, compiled into the binary)",
		License: "MIT", LicenseURL: "https://huggingface.co/minishlab/potion-code-16M",
		Dim: 256, Vocab: 61826, Bundled: true,
		Files: []File{
			{Name: matrixFile, Size: 16569606, SHA256: "2a182d50aa4fef774601691e64d618024c705f3ee007f3d811ed7b67f2e03449"},
			{Name: tokenizerFile, Size: 1041917, SHA256: "8e84217af15e70e8127c855435fc3d8a4cd91d7bbe686f72e75f188118ec78ae"},
		},
		Note: "int8-quantized copy of the upstream float32 matrix; distilled from nomic-ai/CodeRankEmbed",
	},
	{
		Name: "potion-base-2M", Repo: "minishlab/potion-base-2M", Revision: "389b9f64be5aa4ae7a6bc6fe95ef20ce485ae5da",
		Runtime: RuntimeStatic, Purpose: "general English prose, smallest",
		License: "MIT", LicenseURL: "https://huggingface.co/minishlab/potion-base-2M",
		Dim: 64, Vocab: 29528, Installable: true,
		Files: []File{
			{Name: configFile, Size: 200, SHA256: "b2a89173391ca774c2d7323090a993a9a1553faa5b40eb37bb7cec6685fbea47"},
			{Name: matrixFile, Size: 7559256, SHA256: "f95ffde02ad06f63ae38eb9d400038cd5ccaf8411ec3cb650c6025113f96cbb8"},
			{Name: tokenizerFile, Size: 683666, SHA256: "e67e803f624fb4d67dea1c730d06e1067e1b14d830e2c2202569e3ef0f70bb50"},
		},
	},
	{
		Name: "potion-base-4M", Repo: "minishlab/potion-base-4M", Revision: "9b3cff412d30be9ae8603fe10224c224f3401869",
		Runtime: RuntimeStatic, Purpose: "general English prose",
		License: "MIT", LicenseURL: "https://huggingface.co/minishlab/potion-base-4M",
		Dim: 128, Vocab: 29528, Installable: true,
		Files: []File{
			{Name: configFile, Size: 202, SHA256: "90a28f209637bea10a440b69c1b41b72a24c4cb7d378030172f89c671c254c80"},
			{Name: matrixFile, Size: 15118424, SHA256: "8a7140edd17ffab30ddcff1135eda127df57abfae856203dbd7b3d061295c31a"},
			{Name: tokenizerFile, Size: 683666, SHA256: "e67e803f624fb4d67dea1c730d06e1067e1b14d830e2c2202569e3ef0f70bb50"},
		},
	},
	{
		Name: "potion-base-8M", Repo: "minishlab/potion-base-8M", Revision: "bf8b056651a2c21b8d2565580b8569da283cab23",
		Runtime: RuntimeStatic, Purpose: "general English prose and knowledge notes (recommended companion)",
		License: "MIT", LicenseURL: "https://huggingface.co/minishlab/potion-base-8M",
		Dim: 256, Vocab: 29528, Installable: true,
		Files: []File{
			{Name: configFile, Size: 202, SHA256: "2a6ac0e9aaa356a68a5688070db78fc3a464fefe85d2f06a1905ce3718687553"},
			{Name: matrixFile, Size: 30236760, SHA256: "f65d0f325faadc1e121c319e2faa41170d3fa07d8c89abd48ca5358d9a223de2"},
			{Name: tokenizerFile, Size: 683666, SHA256: "e67e803f624fb4d67dea1c730d06e1067e1b14d830e2c2202569e3ef0f70bb50"},
		},
	},
	{
		Name: "potion-retrieval-32M", Repo: "minishlab/potion-retrieval-32M", Revision: "6fc8051fab2a1e0ee76689cf08c853792ac285e7",
		Runtime: RuntimeStatic, Purpose: "English query->passage retrieval, largest static option",
		License: "MIT", LicenseURL: "https://huggingface.co/minishlab/potion-retrieval-32M",
		Dim: 512, Vocab: 63091, Installable: true,
		Files: []File{
			{Name: configFile, Size: 202, SHA256: "63c00d90824c832c04ec1d02b6a983fb90489bf049f29fbff15ba481b8a432ee"},
			{Name: matrixFile, Size: 129210456, SHA256: "07609e5bd33aad37900b3fd62f4ec96f6daec88ca4d46b9d8b928bfababf6ea0"},
			{Name: tokenizerFile, Size: 1493150, SHA256: "7d75cbc54318138807c401b0f0c9721117c628b39de8e8e0edb6cb17e0ee7d18"},
		},
	},
	{
		Name: "desert-ant-labs/gist", Repo: "desert-ant-labs/gist", Revision: "a7c1e38a6ff7c83182a5a7bb5e474bff4f871994",
		Runtime: RuntimeNeural, Purpose: "on-device summarization (reference only)",
		License: "LicenseRef-desert-ant-labs-source-available", LicenseURL: "https://license.desertant.com/",
		Note: "LiteRT/TFLite neural graph under a source-available license. Not loadable or installable by Prowl.",
	},
}

// Catalog returns a copy of the known models.
func Catalog() []Entry {
	out := make([]Entry, len(catalog))
	copy(out, catalog)
	return out
}

// Lookup returns the catalog entry with the given name (case-insensitive).
func Lookup(name string) (Entry, bool) {
	for _, e := range catalog {
		if strings.EqualFold(e.Name, name) {
			return e, true
		}
	}
	return Entry{}, false
}

// matchContent returns the catalog entry whose pinned matrix and tokenizer
// hashes equal the given content hashes, so a model loaded from any path is
// recognized by its bytes.
func matchContent(matrixSHA, tokenizerSHA string) (Entry, bool) {
	for _, e := range catalog {
		m, okM := e.file(matrixFile)
		t, okT := e.file(tokenizerFile)
		if okM && okT && m.SHA256 == matrixSHA && t.SHA256 == tokenizerSHA {
			return e, true
		}
	}
	return Entry{}, false
}
