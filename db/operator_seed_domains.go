package db

// OperatorSeedDomains returns the task's operator-approved, non-expanded domain
// scope entries, at most two: enough to tell none, one and ambiguous apart.
func (s *AssetStore) OperatorSeedDomains(taskID int64) ([]string, error) {
	rows, err := s.db.Query(`SELECT DISTINCT COALESCE(NULLIF(domain,''), value) FROM task_scope
WHERE task_id=$1 AND kind IN ('domain','root_domain','subdomain')
  AND approved_by_operator=true AND COALESCE(expanded,false)=false
  AND COALESCE(NULLIF(domain,''), value, '') <> ''
LIMIT 2`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var d string
		if err := rows.Scan(&d); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}
