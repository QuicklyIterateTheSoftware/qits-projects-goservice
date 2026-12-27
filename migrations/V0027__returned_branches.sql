-- A given-up branch that was pushed again is open work (qits-5025). Its row
-- stays, since the clean-up of stale branches must not remove a branch that
-- somebody took back (qits-5441).
--
-- returned_kept_at is the kept_at of the giving up that the branch came back
-- from: a row counts as returned while the two are equal. Given up again, the
-- branch gets another kept_at, also from the version before, which does not
-- know this column and so needs not clear it.
-- looked_at is when the periodic pass last asked whether the branch is there.
alter table given_up_branch add column returned_kept_at timestamptz;
alter table given_up_branch add column looked_at timestamptz;
