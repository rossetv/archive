// The folders the reader may see: their names, how many documents are filed in each, and the first pages inside.
let counts = null;
const firsts = new Map();

// Read again after a paper moves.
export function forget() {
  counts = null;
  firsts.clear();
}
addEventListener('archive:signout', forget);
addEventListener('archive:uploaded', forget);

function filedCounts(api) {
  counts ||= api.get('/api/facets').then((f) => new Map(f.collection.map((v) => [Number(v.value), v.count])))
    // Folders then stand without numbers, and the next ask tries again.
    .catch(() => { counts = null; return null; });
  return counts;
}

function firstPages(api, id) {
  if (!firsts.has(id)) {
    firsts.set(id, api.get(`/api/documents?collection=${id}&sort=added&limit=3`).then((r) => r.documents)
      .catch(() => { firsts.delete(id); return []; }));
  }
  return firsts.get(id);
}

// onShow: the ids of the folders whose first pages are wanted.
export async function folders(ctx, onShow = []) {
  const n = await filedCounts(ctx.api);
  return Promise.all((ctx.me()?.collections || []).map(async (c) => ({
    id: c.id,
    name: c.name,
    count: n ? n.get(c.id) || 0 : null,
    papers: onShow.includes(c.id) ? await firstPages(ctx.api, c.id) : [],
  })));
}

// The folder of a row's collection; one without an id is hidden from the reader and is told nothing more about.
export async function folderOf(ctx, collection) {
  if (!collection) return null;
  if (collection.id == null) return { id: 0, name: collection.name, count: null, papers: [] };
  return (await folders(ctx, [collection.id])).find((f) => f.id === collection.id) || { id: collection.id, name: collection.name, count: null, papers: [] };
}
