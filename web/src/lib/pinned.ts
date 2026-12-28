// The pinned notes each agent gets with the next message to it, for the
// composers: from the snapshot, leaving out notes already on their way in a
// send this browser holds or sends.
import { useCallback } from "react";
import type { Note } from "../gen/semper/v1/semper_pb";
import { useSnapshot } from "./data";
import { notesFor } from "./notes";
import { useNow } from "./now";
import { useNotesOnTheWay } from "./sends";

/** A function from an agent to the notes its next message carries, newest first. */
export function useNotesFor(): (botKey: string) => Note[] {
  const snap = useSnapshot();
  const now = useNow();
  const onTheWay = useNotesOnTheWay();
  const notes = snap.data?.notes;
  const groups = snap.data?.groups;
  return useCallback((botKey: string) => (notes && groups ? notesFor(notes, botKey, groups, now, onTheWay) : []), [notes, groups, now, onTheWay]);
}
