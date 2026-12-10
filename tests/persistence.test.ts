import assert from "node:assert/strict";
import { readFile, readdir } from "node:fs/promises";
import { test } from "node:test";
import { PGlite } from "@electric-sql/pglite";
import { CASE_STATUSES } from "../src/features/cases/status.ts";

const users = {
  alice: "10000000-0000-4000-8000-000000000001",
  bob: "10000000-0000-4000-8000-000000000002",
};
const cases = {
  alice: "20000000-0000-4000-8000-000000000001",
  bob: "20000000-0000-4000-8000-000000000002",
};
const task = "30000000-0000-4000-8000-000000000001";
const action = "40000000-0000-4000-8000-000000000001";
const otherAction = "40000000-0000-4000-8000-000000000002";
const expiredAction = "40000000-0000-4000-8000-000000000003";
const file = "50000000-0000-4000-8000-000000000001";
const evidence = "60000000-0000-4000-8000-000000000001";
const hash = "a".repeat(64);

test("migrations enforce tenant isolation, durable writes and the approval/evidence lifecycle", async (t) => {
  const db = new PGlite();
  t.after(() => db.close());
  // The managed schemas are provided by Supabase. These minimal tables let the
  // same migration and RLS expressions run against PostgreSQL without Docker.
  await db.exec(String.raw`
    create role anon;
    create role authenticated;
    create role service_role bypassrls;
    create schema auth;
    create table auth.users(id uuid primary key);
    create function auth.uid() returns uuid language sql stable as
      $$ select nullif(current_setting('request.jwt.claim.sub', true), '')::uuid $$;
    grant usage on schema auth to authenticated, anon;
    create schema storage;
    create table storage.buckets(id text primary key, name text, public boolean, file_size_limit bigint, allowed_mime_types text[]);
    create table storage.objects(bucket_id text, name text);
    alter table storage.objects enable row level security;
    grant usage on schema storage to authenticated, anon;
    grant select, insert on storage.objects to authenticated, anon;
    create policy existing_storage_policy on storage.objects using (true) with check (true);
  `);
  const migrations = new URL("../supabase/migrations/", import.meta.url);
  for (const path of (await readdir(migrations)).filter((name) => name.endsWith(".sql")).sort()) {
    await db.exec(await readFile(new URL(path, migrations), "utf8"));
  }
  for (const user of Object.values(users)) await db.query("insert into auth.users values ($1)", [user]);

  const owner = async (user: string) => {
    await db.exec("reset role; set role authenticated");
    await db.query("select set_config('request.jwt.claim.sub',$1,false)", [user]);
  };
  const service = () => db.exec("reset role; set role service_role");

  await t.test("database enum matches TypeScript and cases and ready files persist", async () => {
    const { rows } = await db.query<{ status: string }>("select unnest(enum_range(null::public.case_status))::text as status");
    assert.deepEqual(rows.map(({ status }) => status), [...CASE_STATUSES]);
    await service();
    await db.query("insert into cases (id,owner_id,request) values ($1,$2,'Solicitud privada A'),($3,$4,'Solicitud privada B')",
      [cases.alice,users.alice,cases.bob,users.bob]);
    await db.query("insert into case_documents (id,case_id,uploaded_by,file_name,media_type,byte_size,sha256) values ($1,$2,$3,'constancia.pdf','application/pdf',100,$4)",
      [file,cases.alice,users.alice,hash]);
    await db.exec("reset role");
    await db.query("insert into storage.objects values ('expedia-files',$1)", [cases.alice + "/documents/" + file]);
    await owner(users.alice);
    assert.equal((await db.query("select id from case_documents")).rows.length, 0);
    assert.equal((await db.query("select name from storage.objects")).rows.length, 0);
    await service();
    await db.query("update case_documents set storage_state = 'ready' where id = $1", [file]);
    await owner(users.alice);
    assert.deepEqual((await db.query("select status from cases")).rows, [{ status: "draft" }]);
    assert.deepEqual((await db.query("select id from case_documents")).rows, [{ id: file }]);
    assert.equal((await db.query("select kind from activity_events")).rows.length, 2);
    assert.equal((await db.query("select name from storage.objects")).rows.length, 1);
  });

  await t.test("another user cannot read metadata, files, history or write workflow fields", async () => {
    await owner(users.bob);
    assert.deepEqual((await db.query("select id from cases")).rows,[{ id: cases.bob }]);
    assert.deepEqual((await db.query("select id from case_documents")).rows,[]);
    assert.deepEqual((await db.query("select name from storage.objects")).rows,[]);
    assert.deepEqual((await db.query("select kind from activity_events")).rows,[{ kind: "case.created" }]);
    await assert.rejects(db.query("update cases set status = 'completed' where id = $1", [cases.bob]), { code: "42501" });
    await assert.rejects(db.query("insert into storage.objects values ('expedia-files',$1)",[cases.bob + "/documents/forged"]), { code: "42501" });
    await assert.rejects(db.query("select claim_external_action($1,$2,1)", [cases.bob,action]), { code: "42501" });
    await db.exec("reset role; set role anon");
    assert.deepEqual((await db.query("select name from storage.objects")).rows, []);
    await assert.rejects(db.query("select * from cases"), { code: "42501" });
  });

  await t.test("authorization binds owner, action and revision, expires and can be claimed only once", async () => {
    await service();
    await db.query("insert into agent_tasks (id,case_id,agent_role,objective) values ($1,$2,'executor','Preparar envío')", [task,cases.alice]);
    await db.query("update cases set status = 'planning' where id = $1", [cases.alice]);
    await db.query("update cases set status = 'preparing' where id = $1", [cases.alice]);
    await db.query("insert into external_actions (id,case_id,task_id,tool_id,target,description,effect,requires_approval,required) values ($1,$4,$5,'portal','Destino','Primera acción','irreversible',true,true),($2,$4,$5,'portal','Destino','Otra acción','irreversible',true,false),($3,$4,$5,'portal','Destino','Acción vencida','irreversible',true,false)", [action,otherAction,expiredAction,cases.alice,task]);
    await assert.rejects(db.query("update external_actions set status = 'executing' where id = $1", [action]), /valid_action_approval_required/);
    const approval = (await db.query<{ id: string }>("select request_case_approval($1,$2,1,now() + interval '1 hour') as id",[cases.alice,action])).rows[0].id;
    await db.query("update external_actions set status = 'awaiting_approval' where id = $1", [expiredAction]);
    const expired = (await db.query<{ id: string }>("insert into approvals (case_id,action_id,action_revision,requested_from_user_id,requested_at,expires_at) values ($1,$2,1,$3,now()-interval '2 hours',now()-interval '1 hour') returning id",[cases.alice,expiredAction,users.alice])).rows[0].id;

    const approve = "select record_case_approval($1,$2,$3,$4,$5,'approved')";
    await assert.rejects(db.query(approve,[users.bob,cases.alice,action,1,approval]), /case_not_awaiting_approval/);
    await assert.rejects(db.query(approve,[users.alice,cases.alice,action,2,approval]), /action_not_awaiting_approval/);
    await assert.rejects(db.query(approve,[users.alice,cases.alice,expiredAction,1,expired]), /approval_not_pending_or_expired/);
    await assert.rejects(db.query(approve,[users.alice,cases.alice,expiredAction,1,approval]), /approval_not_pending_or_expired/);
    await db.query(approve,[users.alice,cases.alice,action,1,approval]);
    assert.deepEqual((await db.query("select status from cases where id = $1",[cases.alice])).rows,[{ status: "approved" }]);
    await assert.rejects(db.query("update external_actions set target = 'Destino distinto' where id = $1",[action]), /action_scope_is_immutable/);
    await assert.rejects(db.query("update cases set status = 'completed' where id = $1",[cases.alice]), /invalid_case_transition/);
    await db.query("update cases set status = 'executing' where id = $1",[cases.alice]);
    await assert.rejects(db.query("select claim_external_action($1,$2,1)",[cases.alice,otherAction]), /valid_action_approval_required/);
    assert.deepEqual((await db.query("select claim_external_action($1,$2,1) as claimed",[cases.alice,action])).rows,[{ claimed: true }]);
    assert.deepEqual((await db.query("select claim_external_action($1,$2,1) as claimed",[cases.alice,action])).rows,[{ claimed: false }]);
  });

  await t.test("a case can only close after verification of its own evidence and required work", async () => {
    await assert.rejects(db.query("update external_actions set status = 'confirmed' where id = $1",[action]), /action_confirmation_evidence_required/);
    await db.query("update cases set status = 'verifying' where id = $1",[cases.alice]);
    await assert.rejects(db.query("update cases set status = 'completed' where id = $1",[cases.alice]), /verified_completion_required/);
    await db.query("insert into sources (id,case_id,url,title,publisher,purpose,consulted_at,verified_at,verification_note) values ($1,$2,'https://example.test/receipt','Fixture evidence','Test','completion',statement_timestamp(),clock_timestamp(),'Fixture only')",[evidence,cases.alice]);
    await assert.rejects(db.query("update cases set status = 'completed', completion_source_id = $1 where id = $2",[evidence,cases.alice]), /verified_completion_required/);
    await db.query("update external_actions set status = 'confirmed',confirmation_source_id = $1 where id = $2",[evidence,action]);
    await db.query("update agent_tasks set status = 'completed' where id = $1",[task]);
    await db.query("update cases set status = 'completed', completion_source_id = $1 where id = $2",[evidence,cases.alice]);
    await owner(users.alice);
    assert.deepEqual((await db.query("select status, completed_at is not null as closed from cases")).rows,[{ status: "completed", closed: true }]);
    assert.deepEqual((await db.query("select status,decided_by_user_id from approvals where status = 'approved'")).rows,
      [{ status: "approved", decided_by_user_id: users.alice }]);
  });

  await t.test("rejecting an action cancels it, and its replacement requires a separate decision", async () => {
    await service();
    const bobTask = (await db.query<{ id: string }>(
      "insert into agent_tasks (case_id,agent_role,objective) values ($1,'executor','Revisar el alcance') returning id",
      [cases.bob],
    )).rows[0].id;
    await db.query("update cases set status = 'planning' where id = $1", [cases.bob]);
    await db.query("update cases set status = 'preparing' where id = $1", [cases.bob]);
    const previous = (await db.query<{ id: string }>(
      "insert into external_actions (case_id,task_id,tool_id,target,description,effect,requires_approval) values ($1,$2,'portal','Destino anterior','Acción propuesta','irreversible',true) returning id",
      [cases.bob,bobTask],
    )).rows[0].id;
    const denied = (await db.query<{ id: string }>("select request_case_approval($1,$2,1,now()+interval '1 hour') as id",
      [cases.bob,previous])).rows[0].id;
    await db.query("select record_case_approval($1,$2,$3,1,$4,'rejected')",[users.bob,cases.bob,previous,denied]);
    assert.deepEqual((await db.query("select status from external_actions where id = $1",[previous])).rows,[{ status: "cancelled" }]);
    assert.deepEqual((await db.query("select status from cases where id = $1",[cases.bob])).rows,[{ status: "preparing" }]);
    const replacement = (await db.query<{ id: string }>(
      "insert into external_actions (case_id,task_id,revision,replaces_action_id,tool_id,target,description,effect,requires_approval) values ($1,$2,2,$3,'portal','Destino nuevo','Acción corregida','irreversible',true) returning id",
      [cases.bob,bobTask,previous],
    )).rows[0].id;
    const fresh = (await db.query<{ id: string }>("select request_case_approval($1,$2,2,now()+interval '1 hour') as id",
      [cases.bob,replacement])).rows[0].id;
    await assert.rejects(db.query("select record_case_approval($1,$2,$3,2,$4,'approved')",
      [users.bob,cases.bob,replacement,denied]), /approval_not_pending_or_expired/);
    await db.query("select record_case_approval($1,$2,$3,2,$4,'approved')",[users.bob,cases.bob,replacement,fresh]);
    assert.deepEqual((await db.query("select status from cases where id = $1",[cases.bob])).rows,[{ status: "approved" }]);
  });

  await t.test("private responses can be resumed, delivered once, and bound to ready files from the same case", async () => {
    await service();
    const { rows: [{ id: caseId }] } = await db.query<{ id: string }>(
      "insert into cases(owner_id,request) values($1,'Solicitud de prueba') returning id", [users.bob]);
    const ask = "select request_case_information($1,$2,$3,$4) as id";
    const save = "select save_case_information($1,$2,$3,$4,$5,$6,$7) as revision";
    const args = [caseId, "¿Cuál es tu municipio?", "Para identificar la oficina", "text"];
    await assert.rejects(db.query(ask, args), /case_not_awaiting_information/);
    await db.query("update cases set status = 'planning' where id = $1", [caseId]);
    await db.query("update cases set status = 'awaiting_input' where id = $1", [caseId]);
    const { rows: [{ id: requestId }] } = await db.query<{ id: string }>(ask, args);
    const { rows: [{ id: documentRequest }] } = await db.query<{ id: string }>(ask,
      [caseId, "Agrega tu constancia", "Para comprobar el domicilio", "document"]);
    const { rows: [{ id: pendingFile }] } = await db.query<{ id: string }>(
      "insert into case_documents(case_id,uploaded_by,file_name,media_type,byte_size,sha256) values($1,$2,'recibo.pdf','application/pdf',100,$3) returning id",
      [caseId, users.bob, hash]);
    const reply = [users.bob, caseId, requestId];
    const document = [users.bob, caseId, documentRequest];
    await assert.rejects(db.query(save, [users.alice, caseId, requestId, 0, "Ajeno", null, false]), /case_not_awaiting_information/);
    await assert.rejects(db.query(save, [...reply, 0, " ", null, true]), /invalid_information_response/);
    await assert.rejects(db.query(save, [...reply, 0, null, pendingFile, true]), /invalid_information_response/);
    await assert.rejects(db.query(save, [...document, 0, null, file, true]), /invalid_information_document/);
    await assert.rejects(db.query(save, [...document, 0, null, pendingFile, true]), /invalid_information_document/);

    const draft = [...reply, 0, "Municipio de prueba", null, false];
    assert.deepEqual((await db.query(save, draft)).rows, [{ revision: 1 }]);
    assert.deepEqual((await db.query(save, draft)).rows, [{ revision: 1 }]);
    await assert.rejects(db.query(save, [...reply, 0, "Versión vieja", null, false]), /information_request_changed/);
    await owner(users.alice);
    assert.deepEqual((await db.query("select response_text from information_requests")).rows, []);
    await owner(users.bob);
    assert.deepEqual((await db.query("select response_text, submitted_at from information_requests where id = $1", [requestId])).rows,
      [{ response_text: "Municipio de prueba", submitted_at: null }]);
    await assert.rejects(db.query(save, draft), { code: "42501" });
    await assert.rejects(db.query("update information_requests set revision=9 where id=$1", [requestId]), { code: "42501" });
    await service();
    const delivery = [...reply, 1, "Municipio corregido", null, true];
    assert.deepEqual((await db.query(save, delivery)).rows, [{ revision: 2 }]);
    await assert.rejects(db.query(save, [...reply, 2, "Edición posterior", null, true]), /information_request_changed/);
    await db.query("update case_documents set storage_state = 'ready' where id = $1", [pendingFile]);
    assert.deepEqual((await db.query(save, [...document, 0, null, pendingFile, true])).rows, [{ revision: 1 }]);
    assert.deepEqual((await db.query("select status from cases where id = $1", [caseId])).rows, [{ status: "awaiting_input" }]);
    await db.query("update cases set status = 'preparing' where id = $1", [caseId]);
    assert.deepEqual((await db.query(save, delivery)).rows, [{ revision: 2 }]);
    await owner(users.bob);
    assert.deepEqual((await db.query("select detail, actor_user_id from activity_events where case_id = $1 and kind = 'information.submitted' and detail->>'request_id' = $2",
      [caseId, requestId])).rows, [{ detail: { request_id: requestId }, actor_user_id: users.bob }]);
  });
});
