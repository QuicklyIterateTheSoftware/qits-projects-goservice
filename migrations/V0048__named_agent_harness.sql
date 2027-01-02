-- Persist the chosen harness for named project agents (e.g. refiner) so reconciles never revert it (qits-6221).
set local lock_timeout = '3s';
alter table named_agent
  add column harness text check (harness is null or harness in ('CLAUDE', 'AGY'));
