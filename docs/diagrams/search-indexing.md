# Search and indexing

How a written resource is chunked and queued, how the processor embeds queued chunks, and how a search runs.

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
        p1["Take queued chunks from the indexing inbox"] --> p2["Embed them with the configured model, adding the document prefix"]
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
        k2 -. "Postgres (planned)" .-> k4["Full-text index: runs of letters and digits, stemmed, no stop words dropped"]
        k3 --> k5["Score with BM25 over the searching project's chunks (code shared by both stores once Postgres exists)"]
        k4 -.-> k5
        q0 -- no --> q2["Embed the query with the configured model, adding the query prefix"]
        q2 --> q3{"Embedder reachable?"}
        q3 -- no --> q4["Fail with a clear error"]
        q3 -- yes --> q5["Similarity search over chunks embedded with the configured model, in this project, leaving out archived items"]
        q5 --> q6{"Which store? (similarity search in the store port is planned; today the chunks are loaded and scored outside it)"}
        q6 -- SQLite --> v1["Scan and score each chunk"]
        q6 -. "Postgres (planned)" .-> v2{"Vector length in storage.postgres.vector_dimensions?"}
        v2 -- yes --> v3["pgvector HNSW cosine index with iterative scans: approximate"]
        v2 -- no --> v4["Exact pgvector scan"]
        v1 --> q7["Keep each resource's best chunk and annotate it with titles"]
        v3 --> q7
        v4 --> q7
        k5 --> q7
        q7 --> q8["Return the hits and the number of items still queued"]
    end

    w8 --> p1
```
