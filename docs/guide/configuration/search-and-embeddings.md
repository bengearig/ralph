---
title: Search and embeddings
order: 7
---

# Search and embeddings

How ralph indexes your plan and documents, and how many results a search returns.
[Search](../systems/search.md) covers using it.

## Embeddings

| Key | Default | Meaning |
|---|---|---|
| `embeddings.provider` | `ollama` | `ollama` or `none`. With `none` nothing is embedded and search matches keywords only. |
| `embeddings.timeout` | `30s` | The time limit of each embedding request. A positive duration. |
| `embeddings.chunk.max_chars` | `2000` | A whole number, at least 100. Documents are split on headings and packed into chunks of up to this many characters. |
| `embeddings.chunk.overlap_chars` | `200` | A whole number, 0 or more and less than `max_chars`. Characters repeated between the pieces of a section too big for one chunk. 0 repeats none. |

After changing the chunk sizes, rewrite the chunks:

```sh
ralph index --rebuild
```

## Ollama

These are checked when the provider is `ollama`.

| Key | Default | Meaning |
|---|---|---|
| `embeddings.ollama.base_url` | `http://localhost:11434` | The Ollama server: an `http` or `https` URL. |
| `embeddings.ollama.model` | `nomic-embed-text` | The embedding model. Must not be blank. |
| `embeddings.ollama.query_prefix` | `auto` | Text put before a search query. `auto` uses the prefix the model's authors give, which ralph knows for `nomic-embed-text`, and none for other models. Any other value is used as written; empty puts nothing before. |
| `embeddings.ollama.document_prefix` | `auto` | The same, for stored text. |

After changing the model or `document_prefix`, the stored embeddings are out of date until you run:

```sh
ralph index
```

## Search

| Key | Default | Meaning |
|---|---|---|
| `search.limit` | `10` | A whole number, at least 1. The most results a search returns when no limit is given, as with `--limit` on `ralph search`. |
