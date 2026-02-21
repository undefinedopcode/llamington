#!/usr/bin/env python3

import sys
import json
import logging
from datetime import datetime
from typing import List, Dict, Optional, Union

logging.basicConfig(level=logging.INFO, format='%(levelname)s: %(message)s')



class Task:
    """Represents a task with a title, priority, and completion status."""

    def __init__(self, title: str, priority: str = "medium"):
        if not title:
            raise ValueError("Task title cannot be empty.")
        self.title = title
        self.priority = priority
        self.created_at = datetime.now()
        self.completed = False
        self.tags = []

    def complete(self) -> None:
        """Mark the task as completed."""
        self.completed = True

    def add_tag(self, tag: str) -> None:
        """Add a tag to the task if it doesn't already exist."""
        if tag not in self.tags:
            self.tags.append(tag)
    def to_dict(self) -> Dict[str, Union[str, bool, List[str]]]:
        """Convert the task to a dictionary for serialization."""
        return {
            "title": self.title,
            "priority": self.priority,
            "created_at": self.created_at.isoformat(),
            "completed": self.completed,
            "tags": self.tags,
        }

    def __str__(self) -> str:
        """Return a string representation of the task."""
        status = "done" if self.completed else "todo"
        return f"[{status}] {self.title} ({self.priority})"
class TaskTracker:
    """Manages a collection of tasks with operations like adding, removing, and searching."""

    VALID_PRIORITIES = ["low", "medium", "high", "critical"]
    PRIORITY_ORDER = {"critical": 0, "high": 1, "medium": 2, "low": 3}

    def __init__(self):
        self.tasks: List[Task] = []

    def add_task(self, title: str, priority: str = "medium") -> Optional[Task]:
        """Add a new task to the tracker."""
        if not title:
            logging.info("Error: Task title cannot be empty.")
            return None
        if priority not in self.VALID_PRIORITIES:
            logging.info(f"Invalid priority: {priority}")
            return None
        task = Task(title, priority)
        self.tasks.append(task)
        logging.info(f"Added: {task}")
        return task

    def complete_task(self, index: int) -> bool:
        """Mark a task as completed by its index."""
        if index < 0 or index >= len(self.tasks):
            logging.info(f"Invalid task index: {index}")
            return False
            return False
        self.tasks[index].complete()
        logging.info(f"Completed: {self.tasks[index]}")
        return True

    def remove_task(self, index: int) -> bool:
        if index < 0 or index >= len(self.tasks):
            logging.info(f"Invalid task index: {index}")
            return False
            print(f"Invalid task index: {index}")
            return False
        removed = self.tasks.pop(index)
        logging.info(f"Removed: {removed}")
        return True

    def list_tasks(self, show_completed: bool = True) -> None:
        """List all tasks, optionally filtering by completion status."""
        if not self.tasks:
            logging.info("No tasks.")
            return
            return

        filtered_tasks = [task for task in self.tasks if show_completed or not task.completed]
        if not filtered_tasks:
            logging.info("No tasks.")
            return
            print("No tasks.")
            return

        for i, task in enumerate(filtered_tasks):
            logging.info(f"  {i}. {task}")

    def search(self, query: str) -> List[Task]:
        """Search tasks by title with case-insensitive matching."""
        if not query:
            return []
        lower_query = query.lower()
        return [task for task in self.tasks if lower_query in task.title.lower()]

    def stats(self) -> Dict[str, Union[int, Dict[str, int]]]:
        """Calculate and print statistics about the tasks."""
        total = len(self.tasks)
        done = sum(1 for t in self.tasks if t.completed)
        pending = total - done

        by_priority = {}
        for task in self.tasks:
            by_priority[task.priority] = by_priority.get(task.priority, 0) + 1

        logging.info(f"Total: {total}  Done: {done}  Pending: {pending}")
        logging.info("By priority:")
        for p in self.VALID_PRIORITIES:
            count = by_priority.get(p, 0)
            bar = "#" * count
            logging.info(f"  {p:8s} {bar} ({count})")

        return {
            "total": total,
            "done": done,
            "pending": pending,
            "by_priority": by_priority
        }

    def save(self, filename: str) -> None:
        """Save tasks to a JSON file."""
        try:
            data = [t.to_dict() for t in self.tasks]
            with open(filename, "w") as f:
                json.dump(data, f)
            logging.info(f"Saved {len(self.tasks)} tasks to {filename}")
        except (IOError, OSError) as e:
            logging.info(f"Error saving tasks: {e}")

    def load(self, filename: str) -> None:
        """Load tasks from a JSON file."""
        try:
            with open(filename) as f:
                data = json.load(f)
            for item in data:
                task = Task(item["title"], item["priority"])
                task.completed = item["completed"]
                task.tags = item["tags"]
                task.created_at = datetime.fromisoformat(item["created_at"])
                self.tasks.append(task)
            logging.info(f"Loaded {len(data)} tasks from {filename}")
        except (IOError, OSError, json.JSONDecodeError) as e:
            logging.info(f"Error loading tasks: {e}")

    def sort_tasks(self, key: str = "priority") -> None:
        """Sort tasks by a specified key (priority, title, or status)."""
        if key == "priority":
            self.tasks.sort(key=lambda t: self.PRIORITY_ORDER[t.priority])
        elif key == "title":
            self.tasks.sort(key=lambda t: t.title)
        elif key == "status":
            self.tasks.sort(key=lambda t: t.completed)
        else:
            logging.info(f"Invalid sort key: {key}. Use 'priority', 'title', or 'status'.")
            return
        logging.info("Tasks sorted.")

    def get_overdue_summary(self) -> str:
        """Return a summary string of incomplete tasks."""
        pending = [t for t in self.tasks if not t.completed]
        if not pending:
            return "All tasks complete!"
        lines = [f"You have {len(pending)} pending tasks:"]
        for t in pending:
            lines.append(f"  - {t.title}")
        return "\n".join(lines)

def print_help() -> None:
    """Print a help message with available commands and usage instructions."""
    print("""
Task Tracker Commands:
  add <title> [priority]  - Add a new task
  done <index>            - Mark task complete
  rm <index>              - Remove a task
  list                    - Show all tasks
  list pending            - Show only pending tasks
  search <query>          - Search tasks
  stats                   - Show statistics
  sort [priority|title]   - Sort tasks
  save <file>             - Save to JSON
  load <file>             - Load from JSON
  help                    - Show this help
  quit                    - Exit
""")

def main() -> None:
    """Main function to run the task tracker."""
    tracker = TaskTracker()
    print("Task Tracker v0.1")
    print("Type 'help' for commands.\n")

    while True:
        try:
            line = input("> ").strip()
        except EOFError:
            break

        if not line:
            continue

        parts = line.split(maxsplit=1)
        cmd = parts[0].lower()
        arg = parts[1] if len(parts) > 1 else ""

        if cmd == "quit" or cmd == "exit":
            break
        elif cmd == "help":
            print_help()
        elif cmd == "add":
            if not arg:
                logging.info("Usage: add <title> [priority]")
            words = arg.rsplit(maxsplit=1)
            if len(words) == 2 and words[1] in TaskTracker.VALID_PRIORITIES:
                tracker.add_task(words[0], words[1])
            else:
                tracker.add_task(arg)
        elif cmd == "done":
            try:
                tracker.complete_task(int(arg))
            except ValueError:
                logging.info("Usage: done <index>")
        elif cmd == "done":
            try:
                tracker.complete_task(int(arg))
            except ValueError:
                logging.info("Usage: done <index>")
        elif cmd == "rm":
            try:
                tracker.remove_task(int(arg))
            except ValueError:
                logging.info("Usage: rm <index>")
        elif cmd == "rm":
            try:
                tracker.remove_task(int(arg))
            except ValueError:
                logging.info("Usage: rm <index>")
        elif cmd == "list":
            if arg == "pending":
                tracker.list_tasks(show_completed=False)
            else:
                tracker.list_tasks()
        elif cmd == "search":
            results = tracker.search(arg)
            if results:
                for r in results:
                    logging.info(f"  {r}")
            else:
                logging.info("No matches.")
        elif cmd == "stats":
            tracker.stats()
        elif cmd == "sort":
            tracker.sort_tasks(arg if arg else "priority")
        elif cmd == "save":
            if not arg:
                logging.info("Usage: save <filename>")
            else:
                tracker.save(arg)
        elif cmd == "load":
            if not arg:
                logging.info("Usage: load <filename>")
            else:
                tracker.load(arg)
        else:
            logging.info(f"Unknown command: {cmd}. Type 'help' for commands.")

    logging.info("Goodbye!")

if __name__ == "__main__":
    main()