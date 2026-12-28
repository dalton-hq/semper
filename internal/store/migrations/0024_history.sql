-- Approval history (DECISIONS 207) is read from the input log: every command
-- the person gave, newest first, with how its delivery ended. These indexes
-- keep that read from scanning every raw entry Semper recorded: inputs by
-- kind and place, and the outbox row of a command input.
CREATE INDEX inputs_by_kind ON inputs (kind, seq);
CREATE INDEX outbox_by_input ON outbox (command_input_seq);
