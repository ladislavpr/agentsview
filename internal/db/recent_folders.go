package db

import "context"

// RecentFolders returns up to limit folders sessions ran in, the one with
// the latest activity first. Sessions in the trash are left out.
func (d *DB) RecentFolders(ctx context.Context, limit int) ([]string, error) {
	rows, err := d.getReader().QueryContext(ctx, `SELECT cwd FROM sessions
 WHERE cwd<>'' AND deleted_at IS NULL
 GROUP BY cwd
 ORDER BY MAX(COALESCE(ended_at, started_at, '')) DESC, cwd
 LIMIT ?`, limit)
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
