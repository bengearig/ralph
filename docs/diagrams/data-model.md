# Data model

The data model, including the search, integration, and hosted entities. An entity is a table of the SQLite schema, under the name given in Groups where the two differ; what is marked future is not in the schema. The Postgres store has the same entities, and differs where marked.

```mermaid
erDiagram
    %% Core planning
    %% A milestone's status is derived from its tasks and is not stored.
    %% Project scope is drawn from the project to its root entities; milestones, tasks, and notes inherit it through their initiative.
    %% An implicit initiative holds exactly one milestone, which holds exactly one task, and a milestone is implicit when its initiative is.
    %% A one-off task's source link belongs to its implicit initiative.
    %% Exported as plan files: initiatives, milestones with their dependencies, tasks, task notes, documents, card records and the source link, plus the clone's own ID file, which is generated from the store identifier and the display IDs. Local to a clone: the other tables outside the hosted identity ones, including PLAN_SYNC_BASE, ORIGIN_ID and IMPORT_RECORD with its links, and the branch and commit records of initiatives, milestones and tasks.
    PROJECT {
        int id PK
        string stable_id UK
        string slug UK
        string name
        int organization_id FK "future: null until organizations exist"
        datetime archived_at
        datetime created_at
        datetime updated_at
    }
    REPOSITORY {
        int id PK
        int project_id FK
        string stable_id UK
        string name
        string remote_url
        string base_branch
        boolean is_primary
        datetime created_at
    }
    INITIATIVE {
        int id PK
        int project_id FK
        string stable_id UK
        string slug UK "unique within the project"
        string title
        string brief "the text exactly as received"
        string parent_card "task manager card the initiative card attaches to"
        string sprint "task manager sprint for its milestone cards"
        boolean implicit "true for the hidden initiative of a one-off task"
        string branch "git record, local to a clone"
        string base_commit "git record, local to a clone"
        datetime archived_at
        datetime created_at
        datetime updated_at
    }
    MILESTONE {
        int id PK
        int initiative_id FK
        int repository_id FK "repository its branch and pull request live in"
        string stable_id UK
        string slug UK "unique within the initiative"
        string title
        string description
        int position
        string branch "git record"
        string base_commit "git record"
        string head_commit "git record"
        string pr_provider "pull request record"
        string pr_namespace "pull request record"
        string pr_repository "pull request record"
        int pr_number "pull request record"
        datetime merged_at "set when the merge into the base branch is recorded"
        datetime created_at
        datetime updated_at
    }
    MILESTONE_DEPENDENCY {
        int milestone_id PK, FK
        int depends_on_id PK, FK
        datetime created_at
    }
    TASK {
        int id PK
        int milestone_id FK
        string stable_id UK
        string title
        string description
        string acceptance_criteria
        string status "PROPOSED, TODO, IN_PROGRESS, BLOCKED, DONE, CANCELLED"
        int position
        int failure_count
        string blocked_reason
        string commit_hash "git record"
        datetime created_at
        datetime updated_at
    }
    TASK_NOTE {
        int id PK
        int task_id FK
        string stable_id UK
        string kind "NOTE, ITERATION, KICKBACK, SUGGESTION"
        string body
        datetime created_at
    }
    DOCUMENT {
        int id PK
        int project_id FK
        int initiative_id FK "null for a project-wide document"
        int origin_initiative_id FK "set when a document was promoted"
        string stable_id UK
        string kind "brief, architecture, design, decision, reference, note"
        string slug UK "unique within its scope"
        string title
        string body
        datetime archived_at
        datetime created_at
        datetime updated_at
    }
    IMPORT_RECORD {
        int id PK
        int project_id FK
        string path UK "project-relative path"
        string content "snapshot when queued"
        string content_hash
        int size
        string status "pending, done, skipped, deferred"
        string last_done_hash "hash of the content last processed"
        string note
        datetime queued_at
        datetime processed_at
    }
    IMPORT_LINK {
        int import_record_id PK, FK
        int document_id PK, FK
        string relation PK "created, updated, decision"
        datetime created_at
    }
    STORE_META {
        string key PK
        string value "for example the store identifier"
    }

    %% Search
    %% Postgres: no FTS table; CHUNK has a words column, the chunk's folded words, under a full-text index. Embeddings are in one untyped pgvector column, with an HNSW cosine index on embedding::vector(N) where dims = N for each length N in storage.postgres.vector_dimensions.
    CHUNK {
        int id PK
        string owner_kind "initiative, milestone, task, document; the owner gives the project"
        int owner_id
        int initiative_id "for filtering"
        int seq
        string text "keyword search: SQLite FTS5 table chunks_fts"
        string words "Postgres only: the words of the text, under a full-text index"
        string content_hash
        string model "embedding model identity"
        int dims
        blob embedding "Postgres: pgvector vector, indexed per configured length"
    }
    INDEX_INBOX {
        int id PK
        int project_id FK
        string owner_kind "one row per resource waiting to be embedded"
        int owner_id
        datetime queued_at
        int attempts
        string last_error
        datetime next_attempt_at
        datetime claimed_until
    }

    MILESTONE_CLAIM {
        int milestone_id PK, FK
        string holder "the claiming clone's ID"
        string host "name of the holder's machine"
        string work "ID of what is run: the milestone, or a one-off task"
        int principal_id FK "principal"
        datetime started_at
    }

    %% Integrations
    %% PLAN_SYNC_BASE is local to a clone and never exported.
    PLAN_SYNC_BASE {
        int project_id PK, FK
        string kind PK "initiative, milestone, task, task_note, document, card, source"
        string stable_id PK "the resource, or for a card or source the file key"
        string content "canonical text of the resource file as last exported or imported"
        datetime synced_at
    }
    %% ORIGIN_ID is set by import; the pairs come from the other clones' ID files; a resource can have one row per other clone that knows it, and it is used to match commit trailers.
    %% ORIGIN_ID.entity_id points at the resource named by kind.
    ORIGIN_ID {
        string kind PK
        int entity_id PK "the local resource"
        string origin_store_id PK "the store the ID was assigned in"
        int origin_display "the number of the display ID that store gave it"
    }
    CARD {
        string kind PK
        int entity_id PK
        string provider PK
        string card_key
        string url
        string content_hash "what was last pushed"
        string last_error
        datetime attempted_at
        datetime synced_at
        string parent_key
    }
    INITIATIVE_SOURCE {
        int initiative_id PK, FK
        string provider
        string namespace
        string repository
        int issue_number
        string url
        string snapshot_hash "hash of the issue text last reviewed against the brief"
        string revision "the issue's revision marker when last reviewed"
        datetime checked_at "last drift check"
        datetime drift_flagged_at "empty when there is no drift"
        datetime created_at
        datetime updated_at
    }
    EVENT {
        int id PK
        int project_id FK
        string type
        int version
        string kind "resource kind"
        int resource_id
        string payload "json"
        int actor_id FK "principal who made the change; null for local changes"
        datetime created_at
    }
    EVENT_CONSUMER {
        int project_id PK, FK
        string name PK
        int last_event_id "the outbox is queued for it up to here"
    }
    EVENT_DELIVERY {
        int id PK
        int event_id FK "one row per event and consumer"
        string consumer
        int attempts
        string last_error
        datetime next_attempt_at
        datetime claimed_until
        datetime delivered_at
    }
    WEBHOOK_SUBSCRIPTION {
        int id PK
        int project_id FK
        string name "unique within the project"
        string url
        string secret_env "name of the environment variable that holds the signing secret, never the secret itself"
        string event_types "empty means all"
        boolean active
        datetime created_at
    }
    WEBHOOK_DELIVERY {
        int event_id FK "one row per event and subscription"
        int subscription_id FK
        int attempts
        int last_status
        string last_error
        datetime delivered_at
        datetime updated_at
    }

    CARD_JOB {
        int id PK
        int project_id FK
        string kind "sync or reconcile"
        string params "JSON"
        string state "queued, running, done or failed"
        string report "JSON; empty without one"
        string error
        int requested_by FK "principal"
        int attempts "claims so far"
        datetime created_at
        datetime started_at
        datetime finished_at
        datetime claimed_until
    }

    %% Hosted
    PRINCIPAL {
        int id PK
        string name UK
        string kind "api_key first, user later"
        boolean is_admin "server administrator"
        int user_account_id FK "future: null for API-key principals"
        datetime created_at
        datetime disabled_at "null while enabled"
    }
    API_KEY {
        int id PK
        int principal_id FK
        string name
        string key_prefix UK "shown to identify the key"
        string key_hash "the key itself is never stored"
        datetime created_at
        int created_by FK "principal; null when made by the server CLI"
        datetime expires_at "null for none"
        datetime revoked_at
        int revoked_by FK "principal"
        datetime last_used_at
    }
    PROJECT_ACCESS {
        int principal_id PK, FK
        int project_id PK, FK
        string role "read or write"
        datetime created_at
        int created_by FK "principal"
    }

    %% Future: users and organizations
    USER_ACCOUNT {
        int id PK
        string email UK
        string name
        datetime created_at
    }
    ORGANIZATION {
        int id PK
        string slug UK
        string name
        datetime created_at
    }
    ORGANIZATION_MEMBER {
        int organization_id PK, FK
        int user_account_id PK, FK
        string role
        datetime created_at
    }

    PROJECT ||--o{ REPOSITORY : "binds"
    PROJECT ||--o{ INITIATIVE : "owns"
    PROJECT ||--o{ DOCUMENT : "owns"
    PROJECT ||--o{ IMPORT_RECORD : "owns"
    PROJECT ||--o{ EVENT : "emits"
    PROJECT ||--o{ EVENT_CONSUMER : "registers"
    PROJECT ||--o{ INDEX_INBOX : "queues"
    PROJECT ||--o{ PLAN_SYNC_BASE : "keeps the last synced plan"
    PROJECT ||--o{ WEBHOOK_SUBSCRIPTION : "has"
    PROJECT ||--o{ PROJECT_ACCESS : "grants"
    PROJECT ||--o{ CARD_JOB : "queues"
    INITIATIVE ||--o{ MILESTONE : "has"
    REPOSITORY ||--o{ MILESTONE : "hosts the branch of"
    MILESTONE ||--o{ TASK : "orders"
    TASK ||--o{ TASK_NOTE : "records"
    MILESTONE ||--o{ MILESTONE_DEPENDENCY : "waits on"
    MILESTONE ||--o{ MILESTONE_DEPENDENCY : "is awaited by"
    INITIATIVE |o--o{ DOCUMENT : "scopes"
    INITIATIVE |o--o{ DOCUMENT : "is the origin of promoted"
    IMPORT_RECORD ||--o{ IMPORT_LINK : "produced"
    DOCUMENT ||--o{ IMPORT_LINK : "is linked from"
    INITIATIVE ||..o{ CHUNK : "indexed as"
    MILESTONE ||..o{ CHUNK : "indexed as"
    TASK ||..o{ CHUNK : "indexed as"
    DOCUMENT ||..o{ CHUNK : "indexed as"
    INITIATIVE ||..o| INDEX_INBOX : "waits in"
    MILESTONE ||..o| INDEX_INBOX : "waits in"
    TASK ||..o| INDEX_INBOX : "waits in"
    DOCUMENT ||..o| INDEX_INBOX : "waits in"
    INITIATIVE ||..o{ CARD : "has"
    MILESTONE ||..o{ CARD : "has"
    TASK ||..o{ CARD : "has"
    INITIATIVE ||--o| INITIATIVE_SOURCE : "has at most one"
    EVENT ||--o{ EVENT_DELIVERY : "is queued as"
    EVENT ||--o{ WEBHOOK_DELIVERY : "is delivered as"
    WEBHOOK_SUBSCRIPTION ||--o{ WEBHOOK_DELIVERY : "receives"
    PRINCIPAL ||--o{ API_KEY : "authenticates with"
    PRINCIPAL ||--o{ PROJECT_ACCESS : "holds"
    PRINCIPAL |o--o{ EVENT : "is the actor of"
    PRINCIPAL |o--o{ CARD_JOB : "requested"
    MILESTONE ||--o| MILESTONE_CLAIM : "is claimed by"
    PRINCIPAL |o--o{ MILESTONE_CLAIM : "claimed"
    ORGANIZATION |o--o{ PROJECT : "future: owns"
    USER_ACCOUNT |o--o{ PRINCIPAL : "future: acts as"
    ORGANIZATION ||--o{ ORGANIZATION_MEMBER : "future: has"
    USER_ACCOUNT ||--o{ ORGANIZATION_MEMBER : "future: belongs through"
```

## Groups

- Core planning: PROJECT, REPOSITORY, INITIATIVE, MILESTONE, MILESTONE_DEPENDENCY, TASK, TASK_NOTE, DOCUMENT, IMPORT_RECORD, IMPORT_LINK, STORE_META. The git records are columns of INITIATIVE, MILESTONE and TASK; the pull request record is columns of MILESTONE.
- Search: CHUNK, with its full-text table `chunks_fts` in SQLite (a full-text index on the `words` column and no FTS table in Postgres), and INDEX_INBOX.
- Integrations: CARD, INITIATIVE_SOURCE, EVENT, EVENT_CONSUMER, EVENT_DELIVERY, WEBHOOK_SUBSCRIPTION, WEBHOOK_DELIVERY.
- Hosted: PRINCIPAL, API_KEY, PROJECT_ACCESS, CARD_JOB, MILESTONE_CLAIM. They exist only in a server database and are not part of exported plan files. The admin right is on the principal, and principals are never deleted.
- Future: USER_ACCOUNT, ORGANIZATION, ORGANIZATION_MEMBER, and the organization_id and user_account_id columns that point to them.

Table names are the entity names in lower case and plural, such as `task_notes` and `api_keys`, except for IMPORT_RECORD (`imports`), IMPORT_LINK (`import_documents`), and STORE_META, PROJECT_ACCESS, PLAN_SYNC_BASE and INDEX_INBOX, which are named as written in lower case. The Postgres schema also has a table that records its version.

Dotted relationships connect an entity to rows that name it by kind and ID, so they carry no foreign key.

### Claims

A MILESTONE_CLAIM says which clone is running a milestone, or the one-off task whose hidden milestone it is, and there is at most one for each milestone. It has no expiry, records no event and is not part of exported plan files. The holder is an ID that the clone keeps in its untracked `.ralph/clone_id`, not in the database. A local project makes no claims and uses the loop lock instead.

### Deleting a project

Only an archived project can be deleted. Every row that belongs to it goes in one transaction, its grants included; principals, keys and STORE_META stay. CARD rows, which carry no foreign key, go too, those of resources deleted earlier included. No event is recorded, so pending deliveries are discarded and the cards at the task manager are left as they are.

### One-off tasks

The implicit marker is stored on the initiative only; a milestone is implicit because its initiative is. A one-off task is an ordinary task in the hidden milestone of an implicit initiative, and its source link stays on that initiative. Lists skip implicit initiatives and show their tasks apart. Converting a one-off task into a regular initiative clears the marker.
