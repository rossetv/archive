// How somebody is named where there is little room.

const first = (name) => name.trim().split(/\s+/)[0];

// The first name, or the whole name where another of all has the same first name.
export function shortName(name, all) {
  const short = first(name);
  const same = short.toLowerCase();
  return all.some((other) => other !== name && first(other).toLowerCase() === same) ? name : short;
}
