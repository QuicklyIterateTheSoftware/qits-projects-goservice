-- The release of a VERIFIED item is the platform's to ask for (qits-5420).
--
-- Since when it is, for an item that the status API moved to VERIFIED: a restart between the move and
-- the asking loses nothing, and the platform needs no agent of the item. An epic's is null again once it
-- was asked for; every item's is when it leaves VERIFIED. The items that are VERIFIED already have none:
-- the platform releases no old branch that nobody expects. The version before does not know the column.
alter table entity add column release_due_at timestamptz;
