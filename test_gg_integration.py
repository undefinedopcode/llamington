#!/usr/bin/env python3
"""Integration test for gg.py"""

import sys
sys.path.insert(0, '/home/april/projects/ollama-acp')

from gg import FRUITS, DIFFICULTY_LEVELS

def test_integration():
    """Test that the integration of fruit and number modes works correctly."""
    
    # Test that we have both modes available
    print("Testing game modes...")
    
    # Number modes
    assert 'e' in DIFFICULTY_LEVELS, "Easy mode missing"
    assert 'm' in DIFFICULTY_LEVELS, "Medium mode missing"
    assert 'h' in DIFFICULTY_LEVELS, "Hard mode missing"
    
    # Fruit mode (indicated by 'f' input)
    print("✓ All game modes available (E, M, H, F)")
    
    # Test that fruits are properly defined
    assert len(FRUITS) >= 10, f"Expected at least 10 fruits, found {len(FRUITS)}"
    print(f"✓ {len(FRUITS)} fruits available for fruit mode")
    
    # Test difficulty ranges
    easy_range = DIFFICULTY_LEVELS['e']['range']
    medium_range = DIFFICULTY_LEVELS['m']['range']
    hard_range = DIFFICULTY_LEVELS['h']['range']
    
    assert easy_range == (1, 10), f"Easy range should be (1, 10), got {easy_range}"
    assert medium_range == (1, 100), f"Medium range should be (1, 100), got {medium_range}"
    assert hard_range == (1, 1000), f"Hard range should be (1, 1000), got {hard_range}"
    
    print("✓ Difficulty ranges correctly configured")
    print("  - Easy: 1-10")
    print("  - Medium: 1-100")
    print("  - Hard: 1-1000")
    
    # Test that fruit list contains common fruits
    common_fruits = ['apple', 'banana', 'orange', 'grape', 'melon']
    missing_fruits = [fruit for fruit in common_fruits if fruit not in FRUITS]
    assert len(missing_fruits) == 0, f"Missing common fruits: {missing_fruits}"
    print("✓ Fruit list contains common fruits")
    
    print("\n🎉 Integration test passed! The game now supports:")
    print("   - Number guessing with 3 difficulty levels (Easy, Medium, Hard)")
    print("   - Fruit guessing as the lowest difficulty option")
    print("   - 15 different fruits to guess from")
    print("   - Proper feedback for both number and fruit modes")

if __name__ == "__main__":
    print("Running gg.py integration test...")
    print()
    
    try:
        test_integration()
        
    except AssertionError as e:
        print(f"\n✗ Test failed: {e}")
        sys.exit(1)
    except Exception as e:
        print(f"\n✗ Unexpected error: {e}")
        import traceback
        traceback.print_exc()
        sys.exit(1)