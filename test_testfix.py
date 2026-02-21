#!/usr/bin/env python3

import unittest
import json
import os
from datetime import datetime
from testfix import Task, TaskTracker


class TestTask(unittest.TestCase):
    def test_task_creation(self):
        """Test creating a task with a title and priority."""
        task = Task("Test Task", "high")
        self.assertEqual(task.title, "Test Task")
        self.assertEqual(task.priority, "high")
        self.assertFalse(task.completed)
        self.assertEqual(len(task.tags), 0)

    def test_task_completion(self):
        """Test marking a task as completed."""
        task = Task("Test Task")
        task.complete()
        self.assertTrue(task.completed)

    def test_task_tags(self):
        """Test adding tags to a task."""
        task = Task("Test Task")
        task.add_tag("urgent")
        task.add_tag("important")
        self.assertEqual(len(task.tags), 2)
        self.assertIn("urgent", task.tags)
        self.assertIn("important", task.tags)

    def test_task_to_dict(self):
        """Test converting a task to a dictionary."""
        task = Task("Test Task", "high")
        task.add_tag("urgent")
        task_dict = task.to_dict()
        self.assertEqual(task_dict["title"], "Test Task")
        self.assertEqual(task_dict["priority"], "high")
        self.assertEqual(task_dict["completed"], False)
        self.assertEqual(task_dict["tags"], ["urgent"])

    def test_task_str(self):
        """Test string representation of a task."""
        task = Task("Test Task", "high")
        self.assertEqual(str(task), "[todo] Test Task (high)")
        task.complete()
        self.assertEqual(str(task), "[done] Test Task (high)")


class TestTaskTracker(unittest.TestCase):
    def setUp(self):
        """Set up a TaskTracker instance for testing."""
        self.tracker = TaskTracker()

    def test_add_task(self):
        """Test adding a task to the tracker."""
        task = self.tracker.add_task("Test Task", "high")
        self.assertIsNotNone(task)
        self.assertEqual(len(self.tracker.tasks), 1)

    def test_add_task_empty_title(self):
        """Test adding a task with an empty title."""
        task = self.tracker.add_task("")
        self.assertIsNone(task)
        self.assertEqual(len(self.tracker.tasks), 0)

    def test_add_task_invalid_priority(self):
        """Test adding a task with an invalid priority."""
        task = self.tracker.add_task("Test Task", "invalid")
        self.assertIsNone(task)
        self.assertEqual(len(self.tracker.tasks), 0)

    def test_complete_task(self):
        """Test marking a task as completed."""
        self.tracker.add_task("Test Task")
        self.assertTrue(self.tracker.complete_task(0))
        self.assertTrue(self.tracker.tasks[0].completed)

    def test_complete_task_invalid_index(self):
        """Test marking a task as completed with an invalid index."""
        self.assertFalse(self.tracker.complete_task(0))

    def test_remove_task(self):
        """Test removing a task."""
        self.tracker.add_task("Test Task")
        self.assertTrue(self.tracker.remove_task(0))
        self.assertEqual(len(self.tracker.tasks), 0)

    def test_remove_task_invalid_index(self):
        """Test removing a task with an invalid index."""
        self.assertFalse(self.tracker.remove_task(0))

    def test_list_tasks(self):
        """Test listing tasks."""
        self.tracker.add_task("Test Task 1")
        self.tracker.add_task("Test Task 2")
        self.tracker.list_tasks()

    def test_search_tasks(self):
        """Test searching for tasks."""
        self.tracker.add_task("Test Task 1")
        self.tracker.add_task("Test Task 2")
        results = self.tracker.search("Task 1")
        self.assertEqual(len(results), 1)
        self.assertEqual(results[0].title, "Test Task 1")

    def test_stats(self):
        """Test calculating task statistics."""
        self.tracker.add_task("Test Task 1", "high")
        self.tracker.add_task("Test Task 2", "medium")
        self.tracker.complete_task(0)
        stats = self.tracker.stats()
        self.assertEqual(stats["total"], 2)
        self.assertEqual(stats["done"], 1)
        self.assertEqual(stats["pending"], 1)
        self.assertEqual(stats["by_priority"]["high"], 1)
        self.assertEqual(stats["by_priority"]["medium"], 1)

    def test_save_and_load(self):
        """Test saving and loading tasks."""
        self.tracker.add_task("Test Task 1", "high")
        self.tracker.add_task("Test Task 2", "medium")
        self.tracker.complete_task(0)
        
        filename = "test_tasks.json"
        self.tracker.save(filename)
        
        new_tracker = TaskTracker()
        new_tracker.load(filename)
        
        self.assertEqual(len(new_tracker.tasks), 2)
        self.assertEqual(new_tracker.tasks[0].title, "Test Task 1")
        self.assertEqual(new_tracker.tasks[1].title, "Test Task 2")
        self.assertTrue(new_tracker.tasks[0].completed)
        self.assertFalse(new_tracker.tasks[1].completed)
        
        os.remove(filename)

    def test_sort_tasks(self):
        """Test sorting tasks."""
        self.tracker.add_task("Test Task 1", "high")
        self.tracker.add_task("Test Task 2", "medium")
        self.tracker.add_task("Test Task 3", "low")
        
        self.tracker.sort_tasks("priority")
        self.assertEqual(self.tracker.tasks[0].priority, "high")
        self.assertEqual(self.tracker.tasks[1].priority, "medium")
        self.assertEqual(self.tracker.tasks[2].priority, "low")


if __name__ == "__main__":
    unittest.main()