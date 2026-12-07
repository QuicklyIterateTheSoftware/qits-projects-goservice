-- Projects (qits-3390). The Java table `project` of qits_projects, with the
-- same columns, so the one-time import at the cutover (qits-3397) copies rows
-- across. Two differences: the slug is required (every Java row has one since
-- its V44), and delivery_approves is an array (Java keeps a space-joined
-- string; the import splits it).
create table project (
    id                      text primary key,
    name                    text not null,
    slug                    text not null unique,
    description             text,
    -- The project's dns record: all three set, or none.
    dns_domain              text,
    dns_type                text check (dns_type in ('A', 'AAAA', 'CNAME')),
    dns_value               text,
    announced_at            timestamptz,
    -- What the wrapper's .config/qits/project.yml declares, as the
    -- configuration reconcile last read it.
    supports_environments   boolean not null default true,
    front_desk_lifecycle    text not null default 'ON_DEMAND'
                            check (front_desk_lifecycle in ('ALWAYS_ON', 'ON_DEMAND')),
    delivery_enabled        boolean not null default false,
    delivery_enabled_at     timestamptz,
    delivery_start_refined  boolean not null default false,
    delivery_approves       text[] not null default '{}',
    release_feature_freeze  integer,
    causation_id            uuid,
    constraint ck_project_dns check (
        (dns_domain is null and dns_type is null and dns_value is null)
        or (dns_domain is not null and dns_type is not null and dns_value is not null))
);
