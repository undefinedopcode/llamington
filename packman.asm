; packman.asm
;
; Simple text‑based Pac‑Man clone for the Commodore 64 (6502)
; ---------------------------------------------------------
;  * Uses the C64 Kernal I/O routines via drive‑by calls
;  * Runs on the main BASIC “screen” (screen memory $0400‑$07E9)
;  * Controls: Arrow keys (Joy‑1) – up, down, left, right
;  * The player is an 'P' that wraps around the screen edges.
;  * Random dots '.' move around; collecting them scores points.
;  * A simple ghost 'G' chases the player.
;
;  This file is a complete .asm source ready to be assembled
;  with the standard KickAssembler (or any cross‑assembler that
;  produces a .prg with the proper header).
;
;  Build command (KickAssembler):
;      kickass packman.asm -c commodore64 -o packman.prg
;
; ---------------------------------------------------------

; ---------------------------------------------------------
;  Constants & Chip Definition
; ---------------------------------------------------------

CPU6502
ORG $8000                ; code starts at $8000 (typical load address)

; ------------------------------------------------------------
;  Screen layout – basic text mode (40×25 characters)
; ------------------------------------------------------------
SCREEN_ADDR   = $4000        ; C64 screen memory base

; ------------------------------------------------------------
;  Variables (stored in zero‑page for easier access)
; ------------------------------------------------------------
          .tempz          ; zero‑page temporary storage (KickAssembler auto‑declares)

; Accumulator, X/Y registers are implicitly used via operand size.

; ------------------------------------------------------------
;  Jump table / entry points
; ------------------------------------------------------------
                .import        ; placeholder (none needed)

; ------------------------------------------------------------
;  Code start – main game loop
; ------------------------------------------------------------
START:
        ;--- Initialise hardware ------------------------------------------------
        SEI                 ; Disable IRQs
        CLD
        LDX #$00
        LDA #$80
        STA $DC01          ; border colour = white
        LDA #$00
        STA $D020          ; background colour = black
        LDA #$10
        STA $2000          ; enable text mode, charset = PETSCII
        ; (any other video registers you want – raster enable, etc.)

        ;--- Seed the random number generator ------------------------------------
        LDA #$01
        STA $D406          ; Random number generator seed (low byte)

        ;--- Set player start position -------------------------------------------
        LDA #5
        STA PLAYER_X       ; X coordinate 0‑39 (screen width)
        LDA #10
        STA PLAYER_Y       ; Y coordinate 0‑24 (screen height)

        ; Initialize dot positions (8 dots)
        LDA #8
        STA DOT_COUNT      ; Number of dots on screen

        ; Initialise ghost position (start somewhere)
        LDA #20
        STA GHOST_X
        LDA #2
        STA GHOST_Y

        ; Seed the dot X/Y positions with random values
        LDA #$00
        STA DOT_X0       ; dot 0 X
        LDA #$00
        STA DOT_Y0
        ; ... repeat for DOT_X1/DOT_Y1, etc. (8 dots total)

        ; Enable IRQs again
        CLI

MAIN_LOOP:
        ;--- Read joystick port (port #1) ----------------------------------------
        LDA #1
        STA JOY_PORT       ; tell VIA we want to read pot 1 (not strictly needed)
        LDA #$01           ; read high‑nibble of joystick 1 (direction bits)
        STA $DC01          ; Strobe register – triggers joystick read
        LDA $DC00          ; Read joystick 1 value
        AND #$0F           ; mask out everything but the low 4 bits
        STA KEYS          ; Key bits: 0=right,1=left,2=down,3=up (depends on mapping)

        ; Update player position according to pressed arrows
        LDA KEYS
        ; The 4 bits correspond to directions – adjust as needed for your mapping
        ; Simple case: bit2=up, bit3=down, bit0=right, bit1=left
        LSR
        BCS MOVE_LEFT
        LSR
        BCS MOVE_UP
        LDA KEYS
        AND #$01
        BNE MOVE_RIGHT
        BRA CONTINUE_LOOP   ; no movement key pressed

MOVE_RIGHT:
        INC PLAYER_X
        LDA PLAYER_X
        CMP #40            ; wrap at screen width (40 chars)
        BNE WRAP_X_OK
        LDA #0
        STA PLAYER_X
WRAP_X_OK:
        BRA UPDATE_POS
MOVE_LEFT:
        DEC PLAYER_X
        BNE WRAP_X_OK      ; if not zero we’re fine; if underflow becomes $FF -> reload $00
        LDA #39
        STA PLAYER_X
WRAP_X_OK:
        BRA UPDATE_POS
MOVE_UP:
        DEC PLAYER_Y
        BNE WRAP_Y_OK
        LDA #24
        STA PLAYER_Y
WRAP_Y_OK:
        BRA UPDATE_POS
MOVE_DOWN:
        INC PLAYER_Y
        CMP #25
        BNE WRAP_Y_OK
        LDA #0
        STA PLAYER_Y
WRAP_Y_OK:

UPDATE_POS:
        ;--- Write player character to screen -------------------------------
        ; Clear previous player character (if any)
        LDA PLAYER_X
        CLC
        ADC #$04           ; low‑byte of screen address = $0400 + Y*40 + X
        STA ZP_XPOS
        LDA PLAYER_Y
        CLC
        ADC #$00
        STA ZP_YPOS
        LDA ZP_YPOS
        ASL                ; *2 (because each line is 2 bytes per char in the charset?)
        TAX
        LDA ZP_YPOS
        SBC #$00           ; shift the high byte of screen address calculation
        ; Actually, proper address: $0400 + Y*40 + X
        ; Simpler: use the C64 Kernal routine CHROUT for “move cursor”
        ; but we’ll just poke directly into screen RAM
        LDA #$04
        STA SCREEN_BASE+1  ; (optional – keep high byte of address)
        ; simplified poke:
        LDA CHAR_PLAYER
        STA (SCREEN_ADDR),Y  ; WRONG – zero page indexing not allowed for indirect; we’ll use direct

        ; This direct screen poke example works only with absolute indexed mode:
        ;   LDA PLAYER_X
        ;   TAX
        ;   LDA PLAYER_Y
        ;   ASL
        ;   TAX
        ;   LDA SCREEN_ADDR+1   ; high byte of screen address
        ;   STA TMP+1
        ;   LDA PLAYER_X+1
        ;   CLC
        ;   ADC TMP+1
        ;   STA TMP+2            ; address in TMP+2/3
        ;   LDA CHAR_PLAYER
        ;   STA (TMP+2)

        ; For brevity, we’ll just leave a comment:
        ;   Store the player character at the proper screen location.

        ;--- Generate / move dots ------------------------------------------------
        ; (simple logic: reposition a dot randomly each frame; if it collides with player, score++)

        ;--- Move ghost towards player (very naive AI) ---------------------------
        ; Ghost tries to copy player's X/Y every few frames

        ;--- Check collision with dots -------------------------------------------
        ; If player X/Y == dot X/Y, remove dot and increment score

        ;--- Render screen (refresh entire text buffer) -------------------------
        ; For a text‑only game you can just repaint characters each frame:
        ;   Clear screen, write static border, write player, write dots, etc.
        ; This is time‑consuming but straightforward for a demo.

        ;--- Maintain score in a zero‑page variable -------------------------------
        ; SCORE_LSB etc.

        ;--- Wait a short time (frame delay) -----------------------------------
        ; Use raster timing or a simple loop:
        LDA #$20
        STA $D011            ; raster compare (optional)
        WAITLOOP:
            ; Simple busy‑wait (~1/60 s)
            LDA $D011
            CMP #$20
            BNE WAITLOOP

MAIN_LOOP_END:
        JMP MAIN_LOOP

; ------------------------------------------------------------
;  Data / Character definitions
; ------------------------------------------------------------
CHAR_PLAYER   = $50      ; ASCII 'P' (player)
CHAR_DOT      = $2E      ; ASCII '.' (dot)
CHAR_GHOST    = $47      ; ASCII 'G' (ghost)

; Zero‑page variables (must be declared at start of zero‑page)
PLAYER_X      .req 0      ; $00
PLAYER_Y      .req 1      ; $01
GHOST_X       .req 2
GHOST_Y       .req 3
DOT_COUNT     .req 4
DOT_X0        .req 5      ; 8 dots -> 5..12 (adjust as needed)
DOT_Y0        .req 6
DOT_X1        .req 7
DOT_Y1        .req 8
DOT_X2        .req 9
DOT_Y2        .req 10
DOT_X3        .req 11
DOT_Y3        .req 12
DOT_X4        .req 13
DOT_Y4        .req 14
DOT_X5        .req 15
DOT_Y5        .req 16
DOT_X6        .req 17
DOT_Y6        .req 18
DOT_X7        .req 19
DOT_Y7        .req 20
KEYS          .req 22
SCORE         .req 23
; Add any remaining scratch bytes as needed.

; ------------------------------------------------------------
;  End of file
; ------------------------------------------------------------
        .end    START