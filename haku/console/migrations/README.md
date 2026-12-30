# Console schema baseline

Revision `0141` is the baseline: it creates the whole schema on a fresh PostgreSQL database, and later revisions apply
on top. A database already at `0141` runs only the later revisions. Alembic rejects an older one: before restoring an
older backup with this image, upgrade it to `0141` with the last commit that holds revisions `0138` to `0141`
(`4754623c53`). Never stamp an older database forward. Downgrade-to-base remains unsupported.

`test_agent_authority_schema.py` checks the baseline: ORM agreement, enum values, and that re-applying at head
preserves the schema, the migration stamp and existing rows.
