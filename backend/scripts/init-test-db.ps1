# Inicializa o reinicia la base de datos local aislada expedia_test dentro de supabase_db_expedia
# aplicando las migraciones reales de supabase/migrations/ sin tocar la base de desarrollo postgres.
param(
  [string]$Container = "supabase_db_expedia",
  [string]$TestDB = "expedia_test"
)

$ErrorActionPreference = "Stop"

docker exec $Container psql -U postgres -d postgres -c "DROP DATABASE IF EXISTS $TestDB;" -c "CREATE DATABASE $TestDB;"
if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }

$bootstrap = @'
CREATE EXTENSION IF NOT EXISTS pgcrypto;
CREATE SCHEMA IF NOT EXISTS auth;
CREATE TABLE IF NOT EXISTS auth.users (
  id uuid PRIMARY KEY
);
CREATE OR REPLACE FUNCTION auth.uid() RETURNS uuid
LANGUAGE sql STABLE AS $$
  SELECT nullif(current_setting('request.jwt.claim.sub', true), '')::uuid;
$$;
CREATE SCHEMA IF NOT EXISTS storage;
CREATE TABLE IF NOT EXISTS storage.buckets (
  id text PRIMARY KEY,
  name text NOT NULL,
  public boolean NOT NULL DEFAULT false,
  file_size_limit bigint,
  allowed_mime_types text[]
);
CREATE TABLE IF NOT EXISTS storage.objects (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  bucket_id text REFERENCES storage.buckets(id),
  name text,
  owner uuid
);
ALTER TABLE storage.objects ENABLE ROW LEVEL SECURITY;
GRANT USAGE ON SCHEMA public, auth, storage TO anon, authenticated, service_role;
GRANT SELECT, INSERT, UPDATE, DELETE ON ALL TABLES IN SCHEMA storage TO authenticated, service_role;
'@

$bootstrap | docker exec -i $Container psql -U postgres -d $TestDB -v ON_ERROR_STOP=1
if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }

$repoRoot = Resolve-Path (Join-Path $PSScriptRoot "..\..")
Get-ChildItem (Join-Path $repoRoot "supabase\migrations\*.sql") | Sort-Object Name | ForEach-Object {
  Write-Host "Applying $($_.Name) to $TestDB..."
  Get-Content -Raw $_.FullName | docker exec -i $Container psql -U postgres -d $TestDB -v ON_ERROR_STOP=1
  if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }
}

Write-Host "ISOLATED_TEST_DB_READY=$TestDB"
