#!/usr/bin/env python3
"""Test script for gg.py fruit functionality"""

import sys
sys.path.insert(0, '/home/april/projects/ollama-acp')

from gg import FRUITS, get_valid_fruit_input, setup_game, play_game
import io
import unittest.mock

def test_fruit_list():
    """Test that we have a reasonable number of fruits."""
    print(f"✓ Found {len(FRUITS)} fruits: {', '.join(FRUITS)}")
    assert len(FRUITS) > 0, "No fruits defined"
    assert 'apple' in FRUITS, "Apple should be in the fruit list"

def test_fruit_input():
    """Test fruit input function."""
    with unittest.mock.patch('builtins.input', return_value='apple'):
        result = get_valid_fruit_input("Test: ")
        assert result == 'apple', f"Expected 'apple', got '{result}'"
    print("✓ Fruit input function works")

def test_setup_game_fruit_mode():
    """Test setting up a fruit game."""
    with unittest.mock.patch('builtins.input', return_value='f'):
        with unittest.mock.patch('random.choice', return_value='banana'):
            secret, difficulty_range, difficulty_name = setup_game()
            assert difficulty_name == 'Fruit', f"Expected 'Fruit', got '{difficulty_name}'"
            assert difficulty_range is None, f"Expected None for difficulty_range, got {difficulty_range}"
            assert secret == 'banana', f"Expected 'banana', got '{secret}'"
    print("✓ Fruit game setup works")

def test_play_game_fruit_mode():
    """Test playing a fruit game."""
    # Mock the input to provide correct answer on first try
    with unittest.mock.patch('builtins.input', return_value='apple'):
        attempts = play_game('apple', None, 'Fruit')
        assert attempts == 1, f"Expected 1 attempt, got {attempts}"
    print("✓ Fruit game play works")

def test_play_game_fruit_mode_multiple_attempts():
    """Test playing a fruit game with multiple attempts."""
    # Mock the input to provide wrong answers first, then correct
    inputs = ['banana', 'orange', 'apple']
    with unittest.mock.patch('builtins.input', side_effect=inputs):
        attempts = play_game('apple', None, 'Fruit')
        assert attempts == 3, f"Expected 3 attempts, got {attempts}"
    print("✓ Fruit game with multiple attempts works")

if __name__ == "__main__":
    print("Testing gg.py fruit functionality...")
    print()
    
    try:
        test_fruit_list()
        test_fruit_input()
        test_setup_game_fruit_mode()
        test_play_game_fruit_mode()
        test_play_game_fruit_mode_multiple_attempts()
        
        print()
        print("All fruit functionality tests passed! ✓")
        
    except AssertionError as e:
        print(f"\n✗ Test failed: {e}")
        sys.exit(1)
    except Exception as e:
        print(f"\n✗ Unexpected error: {e}")
        import traceback
        traceback.print_exc()
        sys.exit(1)