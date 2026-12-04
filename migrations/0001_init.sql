-- M0: initial migration.
--
-- Its job is to prove the pipeline end to end (file discovery, ordering,
-- transactional apply, bookkeeping) and to enable the extension we will need
-- from M5 onward for EXCLUDE constraints over time ranges.
--
-- btree_gist is a "trusted" extension on PostgreSQL 13+, so the database
-- owner can install it without superuser rights.
CREATE EXTENSION IF NOT EXISTS btree_gist;
