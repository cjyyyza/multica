-- Intentionally a no-op. Rolling back this repair would narrow the constraint
-- below the origin values existing rows and this fork's writes depend on; the
-- migrations that own those rows restore their own earlier states.
SELECT 1;