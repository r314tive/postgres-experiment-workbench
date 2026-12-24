UPDATE contacts SET label=lower(raw), writes=writes+1 WHERE raw IS NOT NULL AND label IS NULL;
