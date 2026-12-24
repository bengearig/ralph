# Search and indexing

How a written resource is chunked and queued, how the processor embeds queued chunks, and how a search runs. Both stores score similarity and keywords with the same code, so their results differ only where noted in the [guide to Postgres](../guide/operating/postgres.md#how-it-differs-from-sqlite).

```mermaid
flowchart TD
    subgraph write["Write"]
        w1["Resource created or edited"] --> w2["Begin transaction"]
        w2 --> w3["Save the resource"]
        w3 --> w4["Rechunk its text: split on headings outside code fences, pack to the size limit, window oversized sections with overlap, and start each chunk with the title"]
        w4 --> w5{"Chunk unchanged: same content hash and same model?"}
        w5 -- yes --> w6["Keep its embedding"]
        w5 -- no --> w7["Store the chunk without an embedding and, unless the embedder is none, add it to the indexing inbox"]
        w6 --> w8["Commit"]
        w7 --> w8
    end

    subgraph processor["Processor: background poll, one pass and exit, or automatically before another command"]
        p1["Take queued chunks from the indexing inbox"] --> p2["Embed them with the configured model, marked as documents: a prefix for Ollama, a task type for Vertex AI"]
        p2 --> p3{"Embedder reachable?"}
        p3 -- no --> p4["Record the error, keep the items queued, and report it"]
        p3 -- yes --> p5["Store the vectors and remove the items from the inbox"]
        p1 -.-> p6["The same processor also drains the webhook outbox"]
    end

    subgraph search["Search"]
        q1["Query with optional kind and initiative filters"] --> q0{"Embedder is none?"}
        q0 -- yes --> k1["Keyword search over the chunk text"]
        k1 --> k2{"Which store matches the words?"}
        k2 -- SQLite --> k3["FTS5"]
        k2 -- Postgres --> k4["Full-text index: runs of letters and digits, stemmed, no stop words dropped"]
        k3 --> k5["Score with BM25 over the searching project's chunks (code shared by both stores)"]
        k4 --> k5
        q0 -- no --> h1{"Is any chunk that passes the filters embedded with the configured model?"}
        h1 -- "no, and some are waiting" --> h2["Fail, saying to run ralph index, or on a server ralph server reindex --all"]
        h1 -- "no, and none are waiting" --> q8
        h1 -- yes --> q2["Embed the query with the configured model, marked as a query: a prefix for Ollama, a task type for Vertex AI"]
        q2 --> q3{"Embedder reachable?"}
        q3 -- no --> q4["Fail with a clear error"]
        q3 -- yes --> q5["Similarity search over chunks embedded with the configured model, in this project, leaving out archived items unless asked for them"]
        q5 --> q6{"Which store? (the store port's similarity search, over vectors of the query's length)"}
        q6 -- SQLite --> v1["Scan and score each chunk"]
        q6 -- Postgres --> v2["Read the nearest chunks by cosine distance: through the HNSW index, with iterative scans, when the length is in storage.postgres.vector_dimensions (approximate), else by an exact scan"]
        v2 --> v3{"Could a chunk beyond these change the result?"}
        v3 -- yes --> v4["Scan and score every filtered chunk of that length"]
        v3 -- no --> q7["Keep each resource's best chunk and annotate it with titles"]
        v1 --> q7
        v4 --> q7
        k5 --> q7
        q7 --> q8["Return the hits and the number of items still queued"]
    end

    w8 --> p1
```
