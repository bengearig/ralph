Summarize RALPH progress using the `ralph` MCP tools.

Initiative filter (may be empty): (none given)

1. Call `status` (with `initiative_id` if one was given above).
2. For each milestone, report its status and task counts. Call out:
   - `BLOCKED` tasks, with their reasons (`task_list` with status `BLOCKED`, then `task_get`);
   - `PROPOSED` tasks that still need articulation, which someone with write access to the project can do;
   - milestones whose tasks are all `TODO`, which are ready for `ralph loop --milestone <ID>` in a clone connected to the project; `ralph loop` refuses one whose dependency is unmerged, which this server cannot check.
3. Archived initiatives are hidden unless asked for; pass `include_archived` to include them. An archived initiative
   is read-only.
4. Suggest the single most useful next step.

Keep the summary short. Do not change anything.
