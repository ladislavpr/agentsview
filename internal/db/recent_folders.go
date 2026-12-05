package db

import (
	"context"
	"strings"
)

// RecentFolders returns up to limit folders that sessions of machines ran
// in, the one with the latest activity first. Sessions in the trash and
// subagents' sessions (which run in their parent's folder) are left out.
func (d *DB) RecentFolders(ctx context.Context, machines []string, limit int) ([]string, error) {
	if len(machines) == 0 {
		return []string{}, nil
	}
	args := make([]any, 0, len(machines)+1)
	for _, m := range machines {
		args = append(args, m)
	}
	args = append(args, limit)
	rows, err := d.getReader().QueryContext(ctx, `SELECT cwd FROM sessions
 WHERE cwd<>'' AND deleted_at IS NULL AND parent_session_id IS NULL
   AND machine IN (?`+strings.Repeat(",?", len(machines)-1)+`)
 GROUP BY cwd
 ORDER BY MAX(COALESCE(NULLIF(ended_at, ''), NULLIF(started_at, ''), '')) DESC, cwd
 LIMIT ?`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	folders := []string{}
	for rows.Next() {
		var folder string
		if err := rows.Scan(&folder); err != nil {
			return nil, err
		}
		folders = append(folders, folder)
	}
	return folders, rows.Err()
}
