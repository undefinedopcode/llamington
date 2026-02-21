#!/usr/bin/env python3
"""Demonstration of the fruit guessing functionality in gg.py"""

import sys
sys.path.insert(0, '/home/april/projects/ollama-acp')

from gg import FRUITS

def demonstrate_fruit_mode():
    """Demonstrate how the fruit mode works."""
    print("🍎 FRUIT GUESSING GAME DEMONSTRATION 🍎")
    print("=" * 50)
    print()
    
    print("The game now includes a fruit guessing mode!")
    print()
    
    print("📋 AVAILABLE FRUITS:")
    for i, fruit in enumerate(FRUITS, 1):
        print(f"   {i:2d}. {fruit}")
    print()
    
    print("🎮 HOW TO PLAY:")
    print("   1. Run: python3 gg.py")
    print("   2. When prompted for difficulty, enter 'F' for Fruit mode")
    print("   3. The game will show you the list of available fruits")
    print("   4. Try to guess the secret fruit!")
    print()
    
    print("💡 GAME FEATURES:")
    print("   ✓ 15 different fruits to choose from")
    print("   ✓ Simple yes/no feedback (correct/wrong)")
    print("   ✓ Tracks number of attempts")
    print("   ✓ Case-insensitive input")
    print()
    
    print("🎯 EXAMPLE GAMEPLAY:")
    print("   Welcome to Fruit mode! Guess a fruit from: apple, banana, orange, grape, melon, pear, kiwi, mango, pineapple, strawberry, blueberry, raspberry, cherry, watermelon, peach.")
    print("   Enter your fruit guess: banana")
    print("   Wrong fruit! Try again.")
    print("   Enter your fruit guess: orange")
    print("   Wrong fruit! Try again.")
    print("   Enter your fruit guess: apple")
    print("   Congratulations! You guessed the fruit 'apple' in 3 attempt(s).")
    print()
    
    print("🏆 DIFFICULTY LEVELS:")
    print("   E - Easy (numbers 1-10)")
    print("   M - Medium (numbers 1-100)")
    print("   H - Hard (numbers 1-1000)")
    print("   F - Fruits (lowest difficulty - just guess the fruit!)")
    print()
    
    print("🎉 The fruit mode is perfect for:")
    print("   - Young children learning to read")
    print("   - Quick, fun breaks")
    print("   - Testing fruit vocabulary")
    print("   - A lighter challenge than number guessing")
    print()
    
    print("Try it out and enjoy the new fruit guessing experience!")

if __name__ == "__main__":
    demonstrate_fruit_mode()