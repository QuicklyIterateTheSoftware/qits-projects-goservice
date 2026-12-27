-- A withdrawn release request holds, but not at the move to VERIFIED of whoever withdrew it, nor at a later
-- move than the first (qits-5420). The move writes down which request that is, by its qualified id: when it
-- cannot ask at once, a pass does, and still leaves a request alone that is withdrawn after the move. The
-- version before does not know the column.
alter table item_release_branch add column reopens text;
