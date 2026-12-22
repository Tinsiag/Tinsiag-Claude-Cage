// The native tap identifies only a session. Resolve its project using the
// paired computer's fresh grants, never the currently selected project.
export function notificationTarget(id, projects, sessions) {
  if (typeof id !== "string" || !/^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/.test(id)) return null;
  const session = sessions?.find(item => item.id === id);
  if (!session?.workspace || session.archived || session.deleted || session.purged || session.deleting) return null;
  const project = projects?.find(item => item.path === session.workspace || item.folders?.includes(session.workspace));
  return project?.path ? { project: project.path, session: id } : null;
}
