package sqlcdb

import "context"

// EachJournalInventory streams JournalInventory to visit. The inventory reads every retained
// journal payload, which need not fit in memory.
func (q *Queries) EachJournalInventory(ctx context.Context, visit func(JournalInventoryRow) error) error {
	rows, err := q.db.QueryContext(ctx, journalInventory)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var i JournalInventoryRow
		if err := rows.Scan(&i.Owner, &i.SessionID, &i.Kind, &i.FirstSequence, &i.LastSequence, &i.Payload, &i.Floor); err != nil {
			return err
		}
		if err := visit(i); err != nil {
			return err
		}
	}
	return rows.Err()
}
