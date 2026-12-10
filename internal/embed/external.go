package embed

// LoadStatic loads a Model2Vec matrix and WordPiece tokenizer in the same Go
// runtime as the bundled model. Callers accepting external files must enforce
// their size, format, and content identity before calling it.
func LoadStatic(matrix, tokenizer []byte) (*Model, error) {
	return loadModel(matrix, tokenizer)
}
