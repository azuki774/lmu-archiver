-- +goose Up
ALTER TABLE session_results ADD COLUMN race_field_size INTEGER CHECK (race_field_size > 0);
ALTER TABLE session_results ADD COLUMN class_field_size INTEGER CHECK (class_field_size > 0);

-- +goose Down
ALTER TABLE session_results DROP COLUMN race_field_size;
ALTER TABLE session_results DROP COLUMN class_field_size;
