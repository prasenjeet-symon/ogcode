; Outline queries for SQL.
;
; Only schema-defining DDL is captured — a migration or schema file is read for
; its tables, views, indexes, triggers, functions and types, plus the other
; schema objects Postgres DDL declares (schemas, sequences, extensions,
; policies, procedures, roles, databases), and the alter/drop statements that
; go with them. DML (SELECT, INSERT, UPDATE, DELETE) is not a declaration and
; would bury the statements below it in every large migration.
;
; Drops are captured too (kind "drop"): a migration's Down section is a column
; of DROP statements and they are part of what the file declares. COMMENT ON,
; GRANT and REVOKE are schema metadata the outline keeps visible beside the
; objects they name, and REFRESH MATERIALIZED VIEW is captured as "refresh".
;
; Patterns are anchored under (statement), which carries each top-level DDL
; statement whether or not it sits inside a transaction block. The statement
; wrapper itself is not a symbol; the DDL node inside it gives the range.
;
; Doc comments are not matched here. The SQL grammar's `comment` (-- ...) and
; `marginalia` (/* ... */) nodes are preceding siblings, and buildSymbol walks
; them through docStart(). goose directives (`-- +goose Up`) are filtered out
; of the excerpt by isDirective().

(statement (create_table) @def.table)
(statement (create_view) @def.view)
(statement (create_materialized_view) @def.view)
(statement (create_index) @def.index)
(statement (create_trigger) @def.trigger)
(statement (create_function) @def.function)
(statement (create_type) @def.type)
(statement (create_schema) @def.schema)
(statement (create_sequence) @def.sequence)
(statement (create_extension) @def.extension)
(statement (create_policy) @def.policy)
(statement (create_procedure) @def.procedure)
(statement (create_role) @def.role)
(statement (create_database) @def.database)

(statement (alter_table) @def.alter)
(statement (alter_view) @def.alter)
(statement (alter_index) @def.alter)
(statement (alter_sequence) @def.alter)
(statement (alter_schema) @def.alter)
(statement (alter_type) @def.alter)
(statement (alter_materialized_view) @def.alter)
(statement (alter_policy) @def.alter)
(statement (alter_role) @def.alter)
(statement (alter_database) @def.alter)

(statement (drop_table) @def.drop)
(statement (drop_view) @def.drop)
(statement (drop_materialized_view) @def.drop)
(statement (drop_index) @def.drop)
(statement (drop_function) @def.drop)
(statement (drop_procedure) @def.drop)
(statement (drop_type) @def.drop)
(statement (drop_schema) @def.drop)
(statement (drop_sequence) @def.drop)
(statement (drop_extension) @def.drop)
(statement (drop_role) @def.drop)
(statement (drop_database) @def.drop)

(statement (comment_statement) @def.comment)
(statement (grant_statement) @def.grant)
(statement (revoke_statement) @def.revoke)
(statement (refresh_materialized_view) @def.refresh)
