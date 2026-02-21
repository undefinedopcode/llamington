#!/usr/bin/env python3
"""
Python implementation of a number guessing game with fruit mode.

This script allows users to guess a randomly generated number within a specified range,
or guess a fruit from a list. The game tracks the number of attempts and provides
feedback on whether the guess was too high or too low (for numbers) or if the fruit
was correct (for fruits). Users can play multiple rounds and choose to play again
after each game.
"""

import random
import sys
from typing import Tuple, Union


# Constants for difficulty levels
DIFFICULTY_LEVELS = {
    'e': {'name': 'Easy', 'range': (1, 10)},
    'm': {'name': 'Medium', 'range': (1, 100)},
    'h': {'name': 'Hard', 'range': (1, 1000)},
}

# List of fruits for the fruit guessing game
FRUITS = [
    'apple', 'banana', 'orange', 'grape', 'melon', 
    'pear', 'kiwi', 'mango', 'pineapple', 'strawberry',
    'blueberry', 'raspberry', 'cherry', 'watermelon', 'peach'
]


def get_valid_input(prompt: str) -> int:
    """Prompt the user until a valid integer is entered."""
    while True:
        try:
            return int(input(prompt))
        except ValueError:
            print("Invalid input. Please enter a valid integer.")


def get_valid_fruit_input(prompt: str) -> str:
    """Prompt the user until a valid fruit name is entered."""
    while True:
        fruit = input(prompt).strip().lower()
        if fruit:
            return fruit
        print("Please enter a fruit name.")


def get_valid_difficulty() -> Tuple[str, Tuple[int, int]]:
    """Prompt user for difficulty level and return the selected level and range."""
    while True:
        difficulty = input(
            "Choose difficulty level (E for Easy, M for Medium, H for Hard, F for Fruits): "
        ).strip().lower()
        
        if difficulty in DIFFICULTY_LEVELS:
            level_info = DIFFICULTY_LEVELS[difficulty]
            return difficulty, level_info['range']
        elif difficulty == 'f':
            return 'f', None  # Special case for fruits
        else:
            print("Invalid difficulty level. Please choose E, M, H, or F.")


def setup_game() -> Tuple[Union[int, str], Union[Tuple[int, int], None], str]:
    """Select difficulty, seed RNG, and display welcome text.
    
    Returns:
        tuple: (secret_number_or_fruit, difficulty_range_or_none, difficulty_name)
    """
    difficulty, difficulty_range = get_valid_difficulty()
    
    if difficulty == 'f':
        # Fruit mode
        secret_fruit = random.choice(FRUITS)
        print(f"Welcome to Fruit mode! Guess a fruit from: {', '.join(FRUITS)}.")
        return secret_fruit, None, 'Fruit'
    else:
        # Number mode
        secret_number = random.randint(*difficulty_range)
        difficulty_name = DIFFICULTY_LEVELS[difficulty]['name']
        print(f"Welcome to {difficulty_name} mode! Guess a number between {difficulty_range[0]} and {difficulty_range[1]}.")
        return secret_number, difficulty_range, difficulty_name


def play_game(secret: Union[int, str], difficulty_range: Union[Tuple[int, int], None], difficulty_name: str) -> int:
    """Play a single game of the guessing game.
    
    Args:
        secret: The number to guess (for number mode) or fruit name (for fruit mode)
        difficulty_range: The range of possible numbers (None for fruit mode)
        difficulty_name: The name of the difficulty level
        
    Returns:
        int: Number of attempts taken to guess correctly
    """
    attempts = 0
    
    if difficulty_name == 'Fruit':
        # Fruit guessing mode
        while True:
            guess = get_valid_fruit_input("Enter your fruit guess: ")
            attempts += 1
            
            if guess == secret:
                print(f"Congratulations! You guessed the fruit '{secret}' in {attempts} attempt(s).")
                return attempts
            else:
                print("Wrong fruit! Try again.")
    else:
        # Number guessing mode
        low, high = difficulty_range
        
        while True:
            guess = get_valid_input("Enter your guess: ")
            attempts += 1
            
            if guess < secret:
                print("Too low! Try again.")
            elif guess > secret:
                print("Too high! Try again.")
            else:
                print(f"Congratulations! You guessed the number in {attempts} attempt(s).")
                return attempts


def play_again() -> bool:
    """Ask the user if they want to play again.
    
    Returns:
        bool: True if user wants to play again, False otherwise
    """
    while True:
        response = input("Would you like to play again? (y/n): ").strip().lower()
        if response in ['y', 'yes']:
            return True
        elif response in ['n', 'no']:
            return False
        else:
            print("Please enter 'y' or 'n'.")


def main():
    """Main game loop."""
    print("Welcome to the Number and Fruit Guessing Game!")
    
    while True:
        secret, difficulty_range, difficulty_name = setup_game()
        attempts = play_game(secret, difficulty_range, difficulty_name)
        
        if not play_again():
            print("Thanks for playing! Goodbye.")
            break


if __name__ == "__main__":
    main()