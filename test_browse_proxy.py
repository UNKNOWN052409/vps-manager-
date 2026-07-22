import asyncio
from playwright.async_api import async_playwright

async def main():
    async with async_playwright() as p:
        browser = await p.chromium.launch(
            headless=False,
            args=[
                '--proxy-server=http://127.0.0.1:8080',
                '--ignore-certificate-errors',
                '--no-sandbox',
                '--disable-web-security'
            ]
        )
        context = await browser.new_context(
            ignore_https_errors=True,
            bypass_csp=True
        )
        page = await context.new_page()
        
        # Test 1: HTTP check
        await page.goto('http://ifconfig.me/ip', wait_until='networkidle')
        text = await page.text_content('body')
        print(f"HTTP: {text.strip()}")
        
        # Test 2: HTTPS check  
        await page.goto('https://ifconfig.me/ip', wait_until='networkidle')
        text = await page.text_content('body')
        print(f"HTTPS: {text.strip()}")
        
        # Test 3: Google
        await page.goto('https://www.google.com', wait_until='networkidle')
        title = await page.title()
        print(f"Google: {title}")
        
        # Test 4: Check proxy IP
        await page.goto('https://api.ipify.org?format=json', wait_until='networkidle')
        text = await page.text_content('body')
        print(f"IP: {text.strip()}")
        
        await browser.close()

asyncio.run(main())
