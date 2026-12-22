import assert from "node:assert/strict";
import test from "node:test";
import { notificationTarget } from "./mobile-cli/notification-route.mjs";

const id = "12345678-1234-4321-aaaa-123456789abc";
const session = {id, workspace: "/second/lib"};
const projects = [{path: "/first"}, {path: "/second", folders: ["/second/lib"]}];

test("a notification uses only the fresh session and its granted project", () => {
  assert.deepEqual(notificationTarget(id, projects, [session]), {project: "/second", session: id});
  assert.equal(notificationTarget(id, projects.slice(0, 1), [session]), null);
  assert.equal(notificationTarget(id, projects, []), null);
  assert.equal(notificationTarget({session: id, project: "/first"}, projects, [session]), null);
  for (const flag of ["archived", "deleted", "purged", "deleting"]) {
    assert.equal(notificationTarget(id, projects, [{...session, [flag]: true}]), null);
  }
});

test("a notification cannot select another session or an arbitrary path", () => {
  for (const invalid of ["", "x", id + "/approval", id.toUpperCase(), id.replace("-4321", "-0321")]) {
    assert.equal(notificationTarget(invalid, projects, [{...session, id: invalid}]), null);
  }
});
