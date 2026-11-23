DO $$
BEGIN
    LOCK TABLE requirement, requirement_event IN ACCESS EXCLUSIVE MODE;
    IF EXISTS (SELECT 1 FROM requirement WHERE notifications_managed_externally)
       OR EXISTS (SELECT 1 FROM requirement_event WHERE notifications_managed_externally) THEN
        RAISE EXCEPTION 'Reconcile externally managed requirement notifications before rolling back their ownership';
    END IF;
    ALTER TABLE requirement_event DROP COLUMN notifications_managed_externally;
    ALTER TABLE requirement DROP COLUMN notifications_managed_externally;
END $$;
