# Prowl Agent M2 - Semantic Search (LOCAL ONLY, not pushed)

Goal: upgrade `similar_code` from FTS-only to hybrid vector+FTS retrieval, backed
by local embeddings (Ollama) stored in sqlite-vec, with graceful fallback.

Tech: github.com/asg017/sqlite-vec-go-bindings/cgo (shares mattn SQLite via Auto()).

## Tasks

### V1 - sqlite-vec store
- store: call sqlite_vec.Auto() once (package init).
- EnableVectors(dim): create vec0 table `vec_chunks(embedding float[dim])` +
  embeddings_meta(model,dim); recreate if dim changed.
- VectorsReady() bool; UpsertChunkVector(chunkID, []float32); VectorSearch(vec,k).
- ChunksWithoutVectors(): chunk ids lacking a vector (for incremental embed).
- On chunk delete (ReplaceFileGraph / deleteFileChildren): delete matching vec rows.
- Test: insert known vectors, KNN ordering; delete cascade clears vectors.

### V2 - embedding pipeline
- assist: keep Ollama.Embed. Add a deterministic test embedder in tests.
- index/embed.go: BuildVectors(ctx, store, inf, model) - embeds chunks without
  vectors in batches, EnableVectors(dim) from first vector, stores.
- Test (deterministic embedder): index fixture, BuildVectors, assert all chunks
  have vectors; re-run is a no-op (incremental).

### V3 - hybrid similar_code + wiring
- query: Querier gains optional inferencer + vector readiness.
  New(s) = FTS-only; NewWithAssist(s, inf) = hybrid.
- SimilarCode: embed query -> VectorSearch(k) + FTS SearchChunks -> RRF merge ->
  ranked cited ChunkHits. Fallback to FTS if no inferencer/vectors.
- serve: when config.AI.Enabled and Ollama Available, BuildVectors after reindex
  and use NewWithAssist; else FTS-only.
- Test: deterministic embedder makes a known chunk closest; assert it ranks first
  and that FTS-only fallback still returns results.

### V4 - verify
- build/test/vet/gofmt green; commit per task (hooks enforce clean messages).
