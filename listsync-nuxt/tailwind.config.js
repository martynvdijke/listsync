/** @type {import('tailwindcss').Config} */
export default {
  content: [
    './components/**/*.{js,vue,ts}',
    './layouts/**/*.vue',
    './pages/**/*.vue',
    './plugins/**/*.{js,ts}',
    './app.vue',
    './error.vue',
  ],
  theme: {
    extend: {
      scale: {
        '98': '0.98',
      },
      colors: {
        // ListSync purple theme
        purple: {
          50: '#faf5ff',
          100: '#f3e8ff',
          200: '#e9d5ff',
          300: '#d8b4fe',
          400: '#bd73e8', // Light purple
          500: '#9d34da', // Main purple
          600: '#8b2db8', // Dark purple
          700: '#7e22ce',
          800: '#6b21a8',
          900: '#581c87',
          950: '#3b0764',
        },
        // Semantic tokens used across the app. These were referenced but never
        // defined, so text hierarchy and status colors silently fell back to
        // inherited values.
        background: '#07050b',
        foreground: '#f5f2fa',
        card: '#120c1a',
        border: '#3b2557',
        muted: '#261a35',
        'muted-foreground': '#a79bb8',
        primary: '#9d34da',
        secondary: '#8b2db8',
        accent: '#bd73e8',
        danger: '#f87171',
        success: '#4ade80',
        warning: '#fbbf24',
        info: '#93c5fd',
      },
      fontFamily: {
        sans: ['"Titillium Web"', 'sans-serif'],
      },
      backgroundColor: {
        'dark': '#000000',
      },
    },
  },
  plugins: [],
  darkMode: 'class',
}
