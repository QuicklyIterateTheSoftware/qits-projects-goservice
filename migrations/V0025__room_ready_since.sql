-- When the keeper first saw a room's item ready for dev, or later (qits-5413);
-- null while it is before that. An hour after it the room's agent goes. No
-- value for the rooms there are: nothing tells when their items became ready,
-- so the first pass sets it, and each has its hour from then. The version
-- before names its columns, so it runs beside this one.
alter table refinement add column ready_since timestamptz;
