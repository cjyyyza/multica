ALTER TABLE requirement
    ADD COLUMN notifications_managed_externally BOOLEAN NOT NULL DEFAULT FALSE;

ALTER TABLE requirement_event
    ADD COLUMN notifications_managed_externally BOOLEAN NOT NULL DEFAULT FALSE;
