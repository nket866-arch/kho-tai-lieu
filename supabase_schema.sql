-- Chạy đoạn SQL này trong Supabase -> SQL Editor -> New query

create table if not exists public.folders (
  id text primary key,
  name text not null,
  parent_id text references public.folders(id) on delete cascade,
  created_at text not null
);

create table if not exists public.documents (
  id text primary key,
  folder_id text references public.folders(id) on delete set null,
  display_name text not null,
  storage_key text not null,
  file_type text not null,
  size_bytes bigint not null default 0,
  content_text text not null default '',
  created_at text not null
);

alter table public.documents
add column if not exists content_text text not null default '';

insert into storage.buckets (id, name, public)
values ('uploads', 'uploads', false)
on conflict (id) do nothing;

grant usage on schema public to service_role;
grant all privileges on table public.folders to service_role;
grant all privileges on table public.documents to service_role;
