const tagRoutePrefix = "~tag/";

export function tagPickerRoute(tag: string, branches: ReadonlySet<string>) {
  let prefix = tag;
  while (!branches.has(prefix)) {
    const slash = prefix.lastIndexOf("/");
    if (slash < 0) return tag;
    prefix = prefix.slice(0, slash);
  }
  return tagRoutePrefix + tag;
}

export function displayedRef(ref: string, type: "branch" | "tag" | "commit") {
  if (type === "commit") return ref.slice(0, 10);
  if (type === "tag" && ref.startsWith(tagRoutePrefix)) return ref.slice(tagRoutePrefix.length);
  return ref;
}
