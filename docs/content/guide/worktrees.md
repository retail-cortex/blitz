---
title: Working in parallel (worktrees)
weight: 25
---

When you ask Blitz to make changes, it normally edits the files in your workspace folder directly. That works great for one task at a time—but if you want to try a risky idea, or have two chats working on different things at the same moment, you don't want them editing the same files at once.

**Worktrees** solve this by giving a chat its own separate copy of your project folder, while still keeping it connected to the same project.

## Think of it like a separate workbench

Imagine you're building something on your main desk, and you want to test a new idea without messing up what's already laid out. Instead of clearing your desk or copying the whole room, you open a second workbench right beside it with a fresh copy of the project.

- **Your main folder stays untouched.** Nothing the agent changes in a worktree affects your main folder until you decide to bring those changes back.
- **Two chats can run at the same time.** One chat can work in your main folder (or one worktree) while another chat works in its own worktree, without stepping on each other's files.
- **When you're happy with the result, you bring it in.** You can review the changes, merge them into your main work in one clean step, or throw the extra copy away if the idea didn't pan out.

## Using worktrees in the Desktop app

Worktree controls are tucked under **Show advanced** in **Settings** so the interface stays simple until you need them.

1. **Start a worktree chat.** Click the arrow next to **New chat** (`+`) in the chat header and choose **New worktree chat**. Blitz creates a separate folder for that chat and opens it right away—the file tree, editor, changes, and terminal all follow whichever chat you're looking at.
2. **Work in parallel.** You can switch to another chat while an agent is still running in a worktree; Blitz keeps each conversation running independently.
3. **Review and merge.** When the agent finishes, open **Changes** to inspect what changed, or click **Merge** in the chat header to bring the worktree's changes into your main branch as a single clean commit and tidy up the extra folder.
4. **Manage all worktrees.** Open **Changes → Worktrees…** (or search **Worktrees** in the `⌘K` palette) to see every worktree in one place:
   - **Unused**: no changes and no linked chat—safe to clean up with **Prune unused**.
   - **Uncommitted changes** or **N commits ahead**: click **View changes** to inspect, **Merge into \<branch\>** to bring the work in, or **Remove** to discard it (Blitz asks before removing anything with unsaved or unmerged work).
5. **Clean up when deleting a chat.** If you delete a chat that still has an unused or clean worktree attached, Blitz offers a checkbox to remove that folder at the same time.

## Using worktrees from the command line

If you use `blitz` in a terminal:

- Start a new session in its own worktree: `blitz --worktree=my-idea` (the short flag `blitz -w` is deprecated)
- List worktrees: `blitz worktrees list`
- Remove one: `blitz worktrees remove <name>`
- Clean up unused ones: `blitz worktrees prune`

## Good to know

- Worktrees are stored inside `.blitz/worktrees/` in your project and are kept out of your project's tracked files automatically.
- Nothing in a worktree is shared or pushed anywhere until you merge it and push your main branch.
