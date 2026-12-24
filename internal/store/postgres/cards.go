package postgres

// projectCards matches the card records of the resources of project $1.
const projectCards = `(kind = 'initiative' AND entity_id IN (SELECT id FROM initiatives WHERE project_id = $1))
	OR (kind = 'milestone' AND entity_id IN (SELECT m.id FROM milestones m
		JOIN initiatives i ON i.id = m.initiative_id WHERE i.project_id = $1))
	OR (kind = 'task' AND entity_id IN (SELECT t.id FROM tasks t
		JOIN milestones m ON m.id = t.milestone_id JOIN initiatives i ON i.id = m.initiative_id WHERE i.project_id = $1))`

// orphanCards matches the card records whose resource is in no project.
const orphanCards = `(kind = 'initiative' AND entity_id NOT IN (SELECT id FROM initiatives))
	OR (kind = 'milestone' AND entity_id NOT IN (SELECT id FROM milestones))
	OR (kind = 'task' AND entity_id NOT IN (SELECT id FROM tasks))`
