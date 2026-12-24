---
title: Search and embeddings
order: 7
---

# Search and embeddings

How ralph indexes your plan and documents, and how many results a search returns.
[Search](../systems/search.md) covers using it.

ralph embeds text with [Ollama](#ollama), the default, or with [Google's Vertex AI](#vertex-ai).

## Embeddings

| Key | Default | Meaning |
|---|---|---|
| `embeddings.provider` | `ollama` | `ollama`, `vertex` or `none`. With `none` nothing is embedded and search matches keywords only. |
| `embeddings.timeout` | `30s` | The time limit of each call to the provider, for a search query or for a batch of chunks, retries included. A positive duration. |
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

## Vertex AI

ralph can also embed with Google's Vertex AI, which suits a
[hosted server](../operating/hosted-server.md#embed-with-vertex-ai) best, though a local project can use it too.

These are checked when the provider is `vertex`. There is no setting for an endpoint, key or
credentials: ralph signs in with Google's Application Default Credentials, and does not take API keys.

| Key | Default | Meaning |
|---|---|---|
| `embeddings.vertex.project` | `""` | The Google Cloud project ID. Required. |
| `embeddings.vertex.location` | `""` | The region the model is served from, such as `us-central1`; not `global`, `us` or `eu`. Required. |
| `embeddings.vertex.model` | `gemini-embedding-001` | The embedding model. Only `gemini-embedding-001` is supported. |
| `embeddings.vertex.dimensions` | `768` | A whole number from 128 to 3072: the length of each vector. With the `postgres` storage driver it must be listed in `storage.postgres.vector_dimensions`, which takes lengths up to 2000; run `ralph db migrate` after adding it. |

### Regions

`location` must be a region, such as `us-central1`. `gemini-embedding-001` is not served from
`global` or from the multi-region names `us` and `eu`, so ralph refuses them. For the regions that serve the model, see
Google's [list of locations](https://docs.cloud.google.com/gemini/platform/resources/locations).

### The Postgres store

With `storage.driver: postgres`, `embeddings.vertex.dimensions` must be listed in
`storage.postgres.vector_dimensions`, or ralph refuses the settings. The default, `768`, is listed by default. For
another length:

```yaml
storage:
  postgres:
    vector_dimensions: [768, 1536]
embeddings:
  vertex:
    dimensions: 1536
```

Then run `ralph db migrate`. The list takes lengths up to 2000, so longer vectors work with SQLite only.

### Set up Vertex AI

1. Enable the Vertex AI API in your Google Cloud project:

   ```sh
   gcloud services enable aiplatform.googleapis.com --project <project ID>
   ```

2. Grant `roles/aiplatform.user` to whoever ralph runs as: your own account, or a service account.

   ```sh
   gcloud projects add-iam-policy-binding <project ID> --member=user:<your email> --role=roles/aiplatform.user
   ```

   For a service account, use `--member=serviceAccount:<service account email>`.

3. Set up Application Default Credentials. As yourself:

   ```sh
   gcloud auth application-default login
   ```

   As a service account, set `GOOGLE_APPLICATION_CREDENTIALS` to the path of its key file instead. On Google Cloud,
   the service account attached to the machine is found by itself.

4. Select the provider, in `.ralph/config.yaml` for a local project:

   ```yaml
   embeddings:
     provider: vertex
     vertex:
       project: <project ID>
       location: us-central1
   ```

5. Check the settings and embed what you already have:

   ```sh
   ralph config validate
   ralph index
   ```

   Then restart Claude Code, so that ralph's MCP server reads the new settings.

`ralph config validate` does not contact Google. ralph looks for credentials only when it first embeds something, so
saving your plan works without them; the text waits to be embedded.

A hosted server is set up [differently](../operating/hosted-server.md#embed-with-vertex-ai), and a
[connected clone](../operating/connected-clone.md) uses its server's settings, not its own.

### What is sent to Google

With `vertex`, ralph sends Google the title and text of your initiatives, milestones, tasks and documents, including
acceptance criteria, when they are indexed, and your search queries when you search. Task notes are not indexed, so
they are not sent. [Look after your data](../journeys/look-after-your-data.md#what-leaves-your-machine) lists
everything that leaves your machine.

### Cost

Google charges per input token, for indexing and for searching. Indexing again pays for the text again. See
[Vertex AI's embedding prices](https://cloud.google.com/model-garden/pricing#embedding-costs).

### Switching provider, model or dimensions

Vectors from different providers, models or lengths are never compared. After you change `embeddings.provider`, or
`embeddings.vertex.dimensions`, the stored embeddings are out of date: a search fails until something is embedded with
the new settings, and then warns about the chunks it could not search. Embed everything again:

```sh
ralph index
```

On a [hosted server](../operating/hosted-server.md), restart `ralph serve` with the new settings, then queue every
project's text for it to embed:

```sh
ralph server reindex --all
```

Changing `project` or `location` does not change the vectors, so nothing needs to be embedded again.

### Limits and retries

ralph never cuts a text short to fit the model. If Google rejects a text as too long, lower
`embeddings.chunk.max_chars` and rewrite the chunks with `ralph index --rebuild`, or `ralph server reindex --all` on a
server.

ralph retries a rate limit or a temporary server error a few times, waiting as long as Google asks, within
`embeddings.timeout`. For the errors it reports, see
[troubleshooting](../operating/troubleshooting.md#search-finds-nothing-or-fails).

## Search

| Key | Default | Meaning |
|---|---|---|
| `search.limit` | `10` | A whole number, at least 1. The most results a search returns when no limit is given, as with `--limit` on `ralph search`. |
