#!/usr/bin/env python3
"""Test script for gg.py number functionality"""

import sys
sys.path.insert(0, '/home/april/projects/ollama-acp')

from gg import DIFFICULTY_LEVELS, get_valid_input, get_valid_difficulty, setup_game, play_game
import unittest.mock

def test_difficulty_levels():
    """Test that difficulty levels are properly defined."""
    assert 'e' in DIFFICULTY_LEVELS, "Easy difficulty missing"
    assert 'm' in DIFFICULTY_LEVELS, "Medium difficulty missing"
    assert 'h' in DIFFICULTY_LEVELS, "Hard difficulty missing"
    
    assert DIFFICULTY_LEVELS['e']['range'] == (1, 10), "Easy range should be (1, 10)"
    assert DIFFICULTY_LEVELS['m']['range'] == (1, 100), "Medium range should be (1, 100)"
    assert DIFFICULTY_LEVELS['h']['range'] == (1, 1000), "Hard range should be (1, 1000)"
    
    print("✓ Difficulty levels properly defined")

def test_number_input():
    """Test number input function."""
    with unittest.mock.patch('builtins.input', return_value='42'):
        result = get_valid_input("Test: ")
        assert result == 42, f"Expected 42, got {result}"
    print("✓ Number input function works")

def test_difficulty_selection():
    """Test difficulty selection."""
    # Test easy
    with unittest.mock.patch('builtins.input', return_value='e'):
        difficulty, difficulty_range = get_valid_difficulty()
        assert difficulty == 'e', f"Expected 'e', got '{difficulty}'"
        assert difficulty_range == (1, 10), f"Expected (1, 10), got {difficulty_range}"
    
    # Test medium
    with unittest.mock.patch('builtins.input', return_value='m'):
        difficulty, difficulty_range = get_valid_difficulty()
        assert difficulty == 'm', f"Expected 'm', got '{difficulty}'"
        assert difficulty_range == (1, 100), f"Expected (1, 100), got {difficulty_range}"
    
    # Test hard
    with unittest.mock.patch('builtins.input', return_value='h'):
        difficulty, difficulty_range = get_valid_difficulty()
        assert difficulty == 'h', f"Expected 'h', got '{difficulty}'"
        assert difficulty_range == (1, 1000), f"Expected (1, 1000), got {difficulty_range}"
    
    print("✓ Difficulty selection works")

def test_setup_game_number_mode():
    """Test setting up a number game."""
    with unittest.mock.patch('builtins.input', return_value='e'):
        with unittest.mock.patch('random.randint', return_value=42):
            secret, difficulty_range, difficulty_name = setup_game()
            assert difficulty_name == 'Easy', f"Expected 'Easy', got '{difficulty_name}'"
            assert difficulty_range == (1, 10), f"Expected (1, 10), got {difficulty_range}"
            assert secret == 42, f"Expected 42, got {secret}"
    print("✓ Number game setup works")

def test_play_game_number_mode():
    """Test playing a number game."""
    # Mock the input to provide correct answer on first try
    with unittest.mock.patch('builtins.input', return_value='42'):
        attempts = play_game(42, (1, 100), 'Medium')
        assert attempts == 1, f"Expected 1 attempt, got {attempts}"
    print("✓ Number game play works")

def test_play_game_number_mode_multiple_attempts():
    """Test playing a number game with multiple attempts."""
    # Mock the input to provide wrong answers first, then correct
    inputs = [20, 30, 40, 42]
    with unittest.mock.patch('builtins.input', side_effect=inputs):
        attempts = play_game(42, (1, 100), 'Medium')
        assert attempts == 4, f"Expected 4 attempts, got {attempts}"
    print("✓ Number game with multiple attempts works")

def test_play_game_number_feedback():
    """Test that number game provides correct feedback."""
    # Test "too low" feedback
    inputs = ['20', '42']  # First guess too low, second correct
    with unittest.mock.patch('builtins.input', side_effect=inputs):
        attempts = play_game(42, (1, 100), 'Medium')
        assert attempts == 2, f"Expected 2 attempts, got {attempts}"
    
    # Test "too high" feedback  
    inputs = ['60', '42']  # First guess too high, second correct
    with unittest.mock.patch('builtins.input', side_effect=inputs):
        attempts = play_game(42, (1, 100), 'Medium')
        assert attempts == 2, f"Expected 2 attempts, got {attempts}"
    
    print("✓ Number game feedback works")

if __name__ == "__main__":
    print("Testing gg.py number functionality...")
    print()
    
    try:
        test_difficulty_levels()
        test_number_input()
        test_difficulty_selection()
        test_setup_game_number_mode()
        test_play_game_number_mode()
        test_play_game_number_mode_multiple_attempts()
        test_play_game_number_feedback()
        
        print()
        print("All number functionality tests passed! ✓")
        
    except AssertionError as e:
        print(f"\n✗ Test failed: {e}")
        sys.exit(1)
    except Exception as e:
        print(f"\n✗ Unexpected error: {e}")
        import traceback
        traceback.print_exc()
        sys.exit(1)